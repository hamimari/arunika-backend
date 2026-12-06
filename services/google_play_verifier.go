package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// ErrPlayBillingNotConfigured is returned when GOOGLE_PLAY_SERVICE_ACCOUNT_JSON
// is unset — there is no persisted purchase to fall back on, so the caller
// must reject the request rather than silently skip verification.
// ST1005 flags the leading capital, but "Google Play Billing" is a proper
// noun — Go's own style guidance allows an error string to begin with one.
// Suppressed here rather than repo-wide so genuinely capitalized error
// strings are still caught elsewhere.
//
//nolint:staticcheck // ST1005: proper noun
var ErrPlayBillingNotConfigured = fmt.Errorf("Google Play Billing is not configured (GOOGLE_PLAY_SERVICE_ACCOUNT_JSON is empty)")

// androidPublisherBaseURL is a var so tests can point verification at an
// httptest server instead of the real Android Publisher API.
var androidPublisherBaseURL = func() string {
	if url := os.Getenv("ANDROID_PUBLISHER_BASE_URL"); url != "" {
		return url
	}
	return "https://androidpublisher.googleapis.com"
}

// androidPackageName returns the Android application ID used in Play
// Developer API paths — defaults to the app's real applicationId.
func androidPackageName() string {
	if v := os.Getenv("ANDROID_PACKAGE_NAME"); v != "" {
		return v
	}
	return "com.arunika"
}

// PlayPurchaseState mirrors Android Publisher's purchases.products
// purchaseState field: 0 = purchased, 1 = canceled, 2 = pending.
type PlayPurchaseState int

const (
	PlayPurchaseStatePurchased PlayPurchaseState = 0
	PlayPurchaseStateCanceled  PlayPurchaseState = 1
	PlayPurchaseStatePending   PlayPurchaseState = 2
)

// PlayProductPurchase mirrors the fields needed from
// purchases.products.get for a one-time ("content") package.
type PlayProductPurchase struct {
	PurchaseState PlayPurchaseState `json:"purchaseState"`
	OrderID       string            `json:"orderId"`
	// ObfuscatedExternalAccountID is what the app passed as
	// applicationUserName; cart purchases carry their order id in it.
	ObfuscatedExternalAccountID string `json:"obfuscatedExternalAccountId"`
	ProductID                   string `json:"productId"`
	// ConsumptionState is 0 (yet to be consumed) or 1 (consumed).
	ConsumptionState int `json:"consumptionState"`
}

// PlaySubscriptionPurchase mirrors the fields needed from
// purchases.subscriptions.get for a "subscription" package.
type PlaySubscriptionPurchase struct {
	OrderID          string `json:"orderId"`
	ExpiryTimeMillis string `json:"expiryTimeMillis"`
	// CancelReason is present once the subscription has been canceled; its
	// absence does not mean active — ExpiryTimeMillis is the source of truth.
	CancelReason *int `json:"cancelReason"`
	// AutoRenewing is false once the user has cancelled; the subscription
	// stays valid until ExpiryTimeMillis.
	AutoRenewing bool `json:"autoRenewing"`
}

// ExternalTransactionPrice mirrors the Android Publisher API's Price type —
// used to report the pre-tax amount and tax amount of a transaction settled
// outside Google Play Billing (see ReportExternalTransaction).
type ExternalTransactionPrice struct {
	Currency    string `json:"currency"`
	PriceMicros string `json:"priceMicros"`
}

// ExternalTransactionAddress mirrors ExternalTransactionAddress — only
// regionCode is needed for Indonesia (administrativeArea is India-only).
type ExternalTransactionAddress struct {
	RegionCode string `json:"regionCode"`
}

// OneTimeExternalTransaction mirrors OneTimeExternalTransaction, used when
// reporting a one-time ("content") package purchase.
type OneTimeExternalTransaction struct {
	ExternalTransactionToken string `json:"externalTransactionToken"`
}

// ExternalSubscription mirrors ExternalSubscription.subscriptionType.
type ExternalSubscription struct {
	// One of SUBSCRIPTION_TYPE_UNSPECIFIED, RECURRING, PREPAID.
	SubscriptionType string `json:"subscriptionType"`
}

// RecurringExternalTransaction mirrors RecurringExternalTransaction, used
// when reporting a "subscription" package purchase.
type RecurringExternalTransaction struct {
	ExternalTransactionToken string               `json:"externalTransactionToken"`
	ExternalSubscription     ExternalSubscription `json:"externalSubscription"`
}

// CreateExternalTransactionRequest mirrors the ExternalTransaction resource
// fields required to create one — see
// https://developers.google.com/android-publisher/api-ref/rest/v3/externaltransactions/createexternaltransaction.
type CreateExternalTransactionRequest struct {
	OriginalPreTaxAmount ExternalTransactionPrice      `json:"originalPreTaxAmount"`
	OriginalTaxAmount    ExternalTransactionPrice      `json:"originalTaxAmount"`
	TransactionTime      string                        `json:"transactionTime"`
	UserTaxAddress       ExternalTransactionAddress    `json:"userTaxAddress"`
	OneTimeTransaction   *OneTimeExternalTransaction   `json:"oneTimeTransaction,omitempty"`
	RecurringTransaction *RecurringExternalTransaction `json:"recurringTransaction,omitempty"`
}

// GooglePlayVerifier calls the Android Publisher API to verify purchase
// tokens reported by the app after a Google Play Billing purchase.
// playPurchaseVerifier is the subset of GooglePlayVerifier that
// PaymentService depends on — narrowed to an interface so tests can inject
// a fake instead of exercising real Google OAuth/HTTP calls.
type playPurchaseVerifier interface {
	VerifyProductPurchase(ctx context.Context, productID, purchaseToken string) (*PlayProductPurchase, error)
	VerifySubscriptionPurchase(ctx context.Context, subscriptionID, purchaseToken string) (*PlaySubscriptionPurchase, error)
	ReportExternalTransaction(ctx context.Context, externalTransactionID string, req CreateExternalTransactionRequest) error
	ListVoidedPurchases(ctx context.Context, since time.Time) ([]VoidedPurchase, error)
	RefundOrder(ctx context.Context, playOrderID string, revoke bool) error
	RevokeSubscriptionPurchase(ctx context.Context, purchaseToken string, prorated bool) error
	GetOrder(ctx context.Context, playOrderID string) (*PlayOrder, error)
	ConsumeProductPurchase(ctx context.Context, productID, purchaseToken string) error
}

// PlayMoney mirrors google.type.Money as the Orders API returns it.
type PlayMoney struct {
	CurrencyCode string `json:"currencyCode"`
	Units        string `json:"units"`
	Nanos        int64  `json:"nanos"`
}

// Amount returns the value as a float (units + nanos), or nil when unset.
func (m *PlayMoney) Amount() *float64 {
	if m == nil || m.Units == "" && m.Nanos == 0 {
		return nil
	}
	units, err := strconv.ParseFloat(m.Units, 64)
	if err != nil {
		units = 0
	}
	v := units + float64(m.Nanos)/1e9
	return &v
}

// PlayOrder mirrors the fields of the Orders API resource that refunds are
// recorded from — see
// https://developers.google.com/android-publisher/api-ref/rest/v3/orders.
// State is e.g. PROCESSED, PENDING_REFUND, PARTIALLY_REFUNDED, REFUNDED.
type PlayOrder struct {
	OrderID      string     `json:"orderId"`
	State        string     `json:"state"`
	Total        *PlayMoney `json:"total"`
	Tax          *PlayMoney `json:"tax"`
	OrderHistory struct {
		RefundEvent *struct {
			EventTime     string `json:"eventTime"`
			RefundReason  string `json:"refundReason"`
			RefundDetails *struct {
				Total *PlayMoney `json:"total"`
				Tax   *PlayMoney `json:"tax"`
			} `json:"refundDetails"`
		} `json:"refundEvent"`
	} `json:"orderHistory"`

	// Raw is the response body as Google sent it, kept for the audit record.
	Raw json.RawMessage `json:"-"`
}

// IsRefunded reports whether Google considers the order (fully) refunded.
func (o *PlayOrder) IsRefunded() bool {
	return o != nil && (o.State == "REFUNDED" || o.OrderHistory.RefundEvent != nil)
}

// VoidedPurchase mirrors the fields needed from
// purchases.voidedpurchases.list — see
// https://developers.google.com/android-publisher/api-ref/rest/v3/purchases.voidedpurchases/list.
// purchaseSpecifiedType: 0 = subscription, 1 = one-time product.
type VoidedPurchase struct {
	PurchaseToken         string `json:"purchaseToken"`
	OrderID               string `json:"orderId"`
	VoidedTimeMillis      string `json:"voidedTimeMillis"`
	VoidedSource          int    `json:"voidedSource"`
	VoidedReason          int    `json:"voidedReason"`
	PurchaseSpecifiedType int    `json:"purchaseSpecifiedType"`
}

type voidedPurchasesResponse struct {
	VoidedPurchases []VoidedPurchase `json:"voidedPurchases"`
	TokenPagination struct {
		NextPageToken string `json:"nextPageToken"`
	} `json:"tokenPagination"`
}

type GooglePlayVerifier struct {
	httpClient *http.Client

	// Credentials are parsed once per distinct service-account JSON and
	// reused; the Google token source caches the OAuth token until expiry.
	credMu      sync.Mutex
	credJSON    string
	tokenSource oauth2.TokenSource
}

func NewGooglePlayVerifier() *GooglePlayVerifier {
	return &GooglePlayVerifier{httpClient: http.DefaultClient}
}

func (v *GooglePlayVerifier) tokenSourceFor(ctx context.Context) (oauth2.TokenSource, bool, error) {
	saJSON, err := loadServiceAccountJSONFromEnv("GOOGLE_PLAY_SERVICE_ACCOUNT_JSON")
	if err != nil {
		return nil, false, err
	}
	if saJSON == "" {
		return nil, false, nil
	}

	v.credMu.Lock()
	defer v.credMu.Unlock()
	if v.tokenSource != nil && v.credJSON == saJSON {
		return v.tokenSource, true, nil
	}

	// Pinned to google.ServiceAccount rather than the deprecated
	// CredentialsFromJSON, which accepts any credential type. If
	// GOOGLE_PLAY_SERVICE_ACCOUNT_JSON were ever replaced with an
	// external-account configuration, that variant would happily fetch tokens
	// from whatever URL the config names; this one rejects it outright.
	creds, err := google.CredentialsFromJSONWithTypeAndParams(
		ctx,
		[]byte(saJSON),
		google.ServiceAccount,
		google.CredentialsParams{
			Scopes: []string{"https://www.googleapis.com/auth/androidpublisher"},
		},
	)
	if err != nil {
		return nil, false, fmt.Errorf("parse service account: %w", err)
	}
	v.credJSON, v.tokenSource = saJSON, creds.TokenSource
	return v.tokenSource, true, nil
}

func (v *GooglePlayVerifier) get(ctx context.Context, path string, out interface{}) error {
	tokenSource, ok, err := v.tokenSourceFor(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrPlayBillingNotConfigured
	}
	token, err := tokenSource.Token()
	if err != nil {
		return fmt.Errorf("get oauth token: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, androidPublisherBaseURL()+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("android publisher request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("android publisher error %d: %s", resp.StatusCode, string(b))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (v *GooglePlayVerifier) post(ctx context.Context, path string, body interface{}) error {
	tokenSource, ok, err := v.tokenSourceFor(ctx)
	if err != nil {
		return err
	}
	if !ok {
		return ErrPlayBillingNotConfigured
	}
	token, err := tokenSource.Token()
	if err != nil {
		return fmt.Errorf("get oauth token: %w", err)
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, androidPublisherBaseURL()+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	req.Header.Set("Content-Type", "application/json")

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("android publisher request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("android publisher error %d: %s", resp.StatusCode, string(b))
	}
	return nil
}

// ReportExternalTransaction reports a purchase settled outside Google Play
// Billing (via Midtrans, chosen by the user in the User Choice Billing
// selection screen) to Google — required within 24 hours of the
// transaction so Play can calculate its service fee.
// externalTransactionID must be unique per transaction; callers pass their
// internal order ID.
func (v *GooglePlayVerifier) ReportExternalTransaction(ctx context.Context, externalTransactionID string, req CreateExternalTransactionRequest) error {
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/externalTransactions?externalTransactionId=%s",
		androidPackageName(), url.QueryEscape(externalTransactionID))
	return v.post(ctx, path, req)
}

// VerifyProductPurchase verifies a one-time ("content") package purchase.
func (v *GooglePlayVerifier) VerifyProductPurchase(ctx context.Context, productID, purchaseToken string) (*PlayProductPurchase, error) {
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/purchases/products/%s/tokens/%s",
		androidPackageName(), url.PathEscape(productID), url.PathEscape(purchaseToken))
	var out PlayProductPurchase
	if err := v.get(ctx, path, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// playInAppProduct is the body of inappproducts.insert for a managed
// (consumable) one-time product priced in IDR.
type playInAppProduct struct {
	PackageName     string                      `json:"packageName"`
	SKU             string                      `json:"sku"`
	Status          string                      `json:"status"`
	PurchaseType    string                      `json:"purchaseType"`
	DefaultPrice    PlayMicros                  `json:"defaultPrice"`
	DefaultLanguage string                      `json:"defaultLanguage"`
	Listings        map[string]playInAppListing `json:"listings"`
}

type PlayMicros struct {
	PriceMicros string `json:"priceMicros"`
	Currency    string `json:"currency"`
}

type playInAppListing struct {
	Title       string `json:"title"`
	Description string `json:"description"`
}

// ErrPlayProductExists is returned by CreateCartProduct when Google already
// has a product with that SKU.
var ErrPlayProductExists = fmt.Errorf("play product already exists")

// CreateCartProduct creates the consumable "cart total" product sku priced
// at priceIdr, with prices for other countries converted by Google.
func (v *GooglePlayVerifier) CreateCartProduct(ctx context.Context, sku string, priceIdr int64) error {
	body := playInAppProduct{
		PackageName:     androidPackageName(),
		SKU:             sku,
		Status:          "active",
		PurchaseType:    "managedUser",
		DefaultPrice:    PlayMicros{PriceMicros: fmt.Sprintf("%d", priceIdr*1_000_000), Currency: "IDR"},
		DefaultLanguage: "id-ID",
		Listings: map[string]playInAppListing{
			"id-ID": {
				Title:       fmt.Sprintf("Keranjang arunika Rp %d", priceIdr),
				Description: "Pembayaran sekali untuk item di keranjang arunika.",
			},
		},
	}
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/inappproducts?autoConvertMissingPrices=true", androidPackageName())
	err := v.post(ctx, path, body)
	if err != nil && strings.Contains(err.Error(), "error 409") {
		return ErrPlayProductExists
	}
	return err
}

// ConsumeProductPurchase consumes a one-time purchase so the same cart total
// product can be bought again. Consuming also acknowledges it, which stops
// Google refunding it automatically after 3 days.
func (v *GooglePlayVerifier) ConsumeProductPurchase(ctx context.Context, productID, purchaseToken string) error {
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/purchases/products/%s/tokens/%s:consume",
		androidPackageName(), url.PathEscape(productID), url.PathEscape(purchaseToken))
	return v.post(ctx, path, struct{}{})
}

// VerifySubscriptionPurchase verifies an auto-renewing subscription purchase.
func (v *GooglePlayVerifier) VerifySubscriptionPurchase(ctx context.Context, subscriptionID, purchaseToken string) (*PlaySubscriptionPurchase, error) {
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/purchases/subscriptions/%s/tokens/%s",
		androidPackageName(), url.PathEscape(subscriptionID), url.PathEscape(purchaseToken))
	var out PlaySubscriptionPurchase
	if err := v.get(ctx, path, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListVoidedPurchases returns purchases voided (refunded, canceled, or
// charged back) since [since] — including Google's own automatic refund of
// any purchase left unacknowledged for 3 days. This is Google's documented
// backend safety net for catching entitlement-affecting events that RTDN
// isn't guaranteed to cover (e.g. one-time product refunds), so it must be
// polled periodically rather than relied on as a push notification — see
// PaymentService.ReconcileVoidedPurchases. Play's own window for this
// endpoint tops out well under a year, so this is meant to run at least
// every few days, not once.
//
// NOTE: the `type` query parameter's exact semantics should be verified
// against Google's live API reference before relying on this in
// production — implemented here from the schema as last fetched (see the
// same caveat already on ReportExternalTransaction).
func (v *GooglePlayVerifier) ListVoidedPurchases(ctx context.Context, since time.Time) ([]VoidedPurchase, error) {
	var all []VoidedPurchase
	pageToken := ""
	for {
		path := fmt.Sprintf("/androidpublisher/v3/applications/%s/purchases/voidedpurchases?startTime=%d&maxResults=1000&type=1",
			androidPackageName(), since.UnixMilli())
		if pageToken != "" {
			path += "&token=" + url.QueryEscape(pageToken)
		}
		var out voidedPurchasesResponse
		if err := v.get(ctx, path, &out); err != nil {
			return nil, err
		}
		all = append(all, out.VoidedPurchases...)
		if out.TokenPagination.NextPageToken == "" {
			break
		}
		pageToken = out.TokenPagination.NextPageToken
	}
	return all, nil
}

// RefundOrder refunds a one-time purchase in full via orders.refund. With
// revoke, Google also takes the item away. Google's response body is empty.
func (v *GooglePlayVerifier) RefundOrder(ctx context.Context, playOrderID string, revoke bool) error {
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/orders/%s:refund?revoke=%t",
		androidPackageName(), url.PathEscape(playOrderID), revoke)
	return v.post(ctx, path, struct{}{})
}

// RevokeSubscriptionPurchase ends a subscription immediately and refunds it
// — the latest charge in full, or prorated for the unused time — via
// purchases.subscriptionsv2.revoke. Google's response body is empty.
func (v *GooglePlayVerifier) RevokeSubscriptionPurchase(ctx context.Context, purchaseToken string, prorated bool) error {
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/purchases/subscriptionsv2/tokens/%s:revoke",
		androidPackageName(), url.PathEscape(purchaseToken))
	kind := "fullRefund"
	if prorated {
		kind = "proratedRefund"
	}
	return v.post(ctx, path, map[string]any{"revocationContext": map[string]any{kind: struct{}{}}})
}

// GetOrder reads an order (state, amounts, refund event) via orders.get.
func (v *GooglePlayVerifier) GetOrder(ctx context.Context, playOrderID string) (*PlayOrder, error) {
	path := fmt.Sprintf("/androidpublisher/v3/applications/%s/orders/%s",
		androidPackageName(), url.PathEscape(playOrderID))
	var raw json.RawMessage
	if err := v.get(ctx, path, &raw); err != nil {
		return nil, err
	}
	var order PlayOrder
	if err := json.Unmarshal(raw, &order); err != nil {
		return nil, fmt.Errorf("decode order: %w", err)
	}
	order.Raw = raw
	return &order, nil
}

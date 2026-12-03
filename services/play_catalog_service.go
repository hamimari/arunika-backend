package services

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
)

const playRegionID = "ID"

// PlayCatalogService reads and writes one-time product prices through the
// Android Publisher API, reusing the purchase verifier's OAuth client.
type PlayCatalogService struct {
	verifier *GooglePlayVerifier
}

func NewPlayCatalogService(verifier *GooglePlayVerifier) *PlayCatalogService {
	return &PlayCatalogService{verifier: verifier}
}

func (s *PlayCatalogService) call(ctx context.Context, method, path string, body, out any) error {
	tokenSource, ok, err := s.verifier.tokenSourceFor(ctx)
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

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method,
		androidPublisherBaseURL()+"/androidpublisher/v3/applications/"+androidPackageName()+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token.AccessToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.verifier.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("android publisher request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("android publisher error %d: %s", resp.StatusCode, string(b))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func idr(amount int64) PlayMoney {
	return PlayMoney{CurrencyCode: "IDR", Units: strconv.FormatInt(amount, 10)}
}

func rupiah(m *PlayMoney) int64 {
	if v := m.Amount(); v != nil {
		return int64(math.Round(*v))
	}
	return 0
}

// regionsVersion asks Google for the current regions version, which a price
// write must name. Google's conversion reports Indonesia's price unchanged
// with no tax, so only the version is used.
func (s *PlayCatalogService) regionsVersion(ctx context.Context, netIdr int64) (string, error) {
	var out struct {
		RegionVersion struct {
			Version string `json:"version"`
		} `json:"regionVersion"`
	}
	body := map[string]any{"price": idr(netIdr)}
	if err := s.call(ctx, http.MethodPost, "/pricing:convertRegionPrices", body, &out); err != nil {
		return "", err
	}
	if out.RegionVersion.Version == "" {
		return "", fmt.Errorf("google play returned no regions version")
	}
	return out.RegionVersion.Version, nil
}

// getProduct reads a one-time product as raw JSON, so that writing it back
// keeps every field this code doesn't know about.
func (s *PlayCatalogService) getProduct(ctx context.Context, sku string) (map[string]any, error) {
	var product map[string]any
	err := s.call(ctx, http.MethodGet, "/oneTimeProducts/"+url.PathEscape(sku), nil, &product)
	return product, err
}

// buyOption picks the purchase option that sells the product: the active buy
// option, else the first buy option.
func buyOption(product map[string]any) (map[string]any, error) {
	options, _ := product["purchaseOptions"].([]any)
	var first map[string]any
	for _, o := range options {
		option, ok := o.(map[string]any)
		if !ok || option["buyOption"] == nil {
			continue
		}
		if option["state"] == "ACTIVE" {
			return option, nil
		}
		if first == nil {
			first = option
		}
	}
	if first == nil {
		return nil, fmt.Errorf("google play product has no buy purchase option")
	}
	return first, nil
}

func regionConfig(option map[string]any) map[string]any {
	configs, _ := option["regionalPricingAndAvailabilityConfigs"].([]any)
	for _, c := range configs {
		if config, ok := c.(map[string]any); ok && config["regionCode"] == playRegionID {
			return config
		}
	}
	return nil
}

// PushPrice writes netIdr as the Indonesian price of a one-time product,
// leaving every other region as Google has it.
func (s *PlayCatalogService) PushPrice(ctx context.Context, sku string, netIdr int64) error {
	version, err := s.regionsVersion(ctx, netIdr)
	if err != nil {
		return err
	}
	product, err := s.getProduct(ctx, sku)
	if err != nil {
		return err
	}
	option, err := buyOption(product)
	if err != nil {
		return err
	}
	if config := regionConfig(option); config != nil {
		config["price"] = idr(netIdr)
	} else {
		configs, _ := option["regionalPricingAndAvailabilityConfigs"].([]any)
		option["regionalPricingAndAvailabilityConfigs"] = append(configs, map[string]any{
			"regionCode": playRegionID, "availability": "AVAILABLE", "price": idr(netIdr),
		})
	}
	query := url.Values{"updateMask": {"purchaseOptions"}, "regionsVersion.version": {version}}
	return s.call(ctx, http.MethodPatch, "/onetimeproducts/"+url.PathEscape(sku)+"?"+query.Encode(), product, nil)
}

// CurrentPrice reads a product's pre-tax price in Indonesia.
func (s *PlayCatalogService) CurrentPrice(ctx context.Context, sku string) (net int64, err error) {
	product, err := s.getProduct(ctx, sku)
	if err != nil {
		return 0, err
	}
	option, err := buyOption(product)
	if err != nil {
		return 0, err
	}
	config := regionConfig(option)
	if config == nil {
		return 0, fmt.Errorf("google play product has no price for region %s", playRegionID)
	}
	encoded, err := json.Marshal(config["price"])
	if err != nil {
		return 0, err
	}
	var price PlayMoney
	if err := json.Unmarshal(encoded, &price); err != nil {
		return 0, err
	}
	return rupiah(&price), nil
}

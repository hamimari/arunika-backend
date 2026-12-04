package services

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// VisionCandidate is one word the server model may answer with.
type VisionCandidate struct {
	ID      int64
	Word    string
	English string
}

// VisionResult is the model's choice. WordID is nil when it is unsure or
// the object is none of the candidates.
type VisionResult struct {
	WordID     *int64
	Confidence float64
}

// VisionClassifier picks which candidate word a photo shows. Implementations
// get the image bytes in memory only and must never persist or log them.
type VisionClassifier interface {
	Classify(ctx context.Context, jpeg []byte, candidates []VisionCandidate) (VisionResult, error)
}

// noneClassifier is the default until the spike picks a provider: always
// unsure, so the app falls back to the 3-picture picker.
type noneClassifier struct{}

func (noneClassifier) Classify(context.Context, []byte, []VisionCandidate) (VisionResult, error) {
	return VisionResult{}, nil
}

// VisionClassifierFromEnv selects the driver with BH_VISION_PROVIDER
// (none | anthropic). BH_VISION_MODEL overrides the Claude model.
func VisionClassifierFromEnv() VisionClassifier {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("BH_VISION_PROVIDER"))) {
	case "anthropic":
		model := strings.TrimSpace(os.Getenv("BH_VISION_MODEL"))
		if model == "" {
			model = "claude-opus-5-5"
		}
		// The SDK reads ANTHROPIC_API_KEY (or another configured credential).
		return &anthropicClassifier{client: anthropic.NewClient(option.WithRequestTimeout(20 * time.Second)), model: model}
	default:
		return noneClassifier{}
	}
}

type anthropicClassifier struct {
	client anthropic.Client
	model  string
}

const bhVisionSystem = `You look at one photo taken by a young child (age 3-6) in an Indonesian home and decide which household object from a closed list it mainly shows.
Answer only with an id from the list. If the main object is not on the list, or you cannot tell, answer word_id null.
confidence is your probability (0 to 1) that the chosen id is correct. Faces may be blurred; ignore people.`

var bhVisionSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"word_id":    map[string]any{"type": []string{"integer", "null"}},
		"confidence": map[string]any{"type": "number"},
	},
	"required":             []string{"word_id", "confidence"},
	"additionalProperties": false,
}

func (c *anthropicClassifier) Classify(ctx context.Context, jpeg []byte, candidates []VisionCandidate) (VisionResult, error) {
	var list strings.Builder
	for _, cand := range candidates {
		fmt.Fprintf(&list, "%d: %s", cand.ID, cand.Word)
		if cand.English != "" {
			fmt.Fprintf(&list, " (%s)", cand.English)
		}
		list.WriteByte('\n')
	}
	resp, err := c.client.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:     c.model,
		MaxTokens: 1024,
		System:    []anthropic.BetaTextBlockParam{{Text: bhVisionSystem}},
		Messages: []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(
			anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
				Data:      base64.StdEncoding.EncodeToString(jpeg),
				MediaType: anthropic.BetaBase64ImageSourceMediaTypeImageJPEG,
			}),
			anthropic.NewBetaTextBlock("Objects:\n"+list.String()),
		)},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortLow,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: bhVisionSchema},
		},
		// A policy decline is re-served by a fallback model in the same call.
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	})
	if err != nil {
		return VisionResult{}, err
	}
	if resp.StopReason == anthropic.BetaStopReasonRefusal {
		slog.Warn("bh vision refusal", "category", resp.StopDetails.Category)
		return VisionResult{}, nil
	}
	for _, block := range resp.Content {
		if t, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			return parseVisionAnswer(t.Text)
		}
	}
	return VisionResult{}, nil
}

// parseVisionAnswer reads the structured {word_id, confidence} answer.
func parseVisionAnswer(text string) (VisionResult, error) {
	var out struct {
		WordID     *int64  `json:"word_id"`
		Confidence float64 `json:"confidence"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		return VisionResult{}, fmt.Errorf("bh vision: bad answer: %w", err)
	}
	return VisionResult{WordID: out.WordID, Confidence: out.Confidence}, nil
}

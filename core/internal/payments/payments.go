// Package payments defines a provider-agnostic gateway boundary. The test
// provider is deterministic and local; the Zarinpal provider speaks the v4
// REST API and only activates when merchant credentials come from the env.
package payments

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type CreateRequest struct {
	PaymentID   string
	Token       string
	AmountToman int64
	Description string
	CallbackURL string
}

type CreateResult struct {
	Authority  string
	PaymentURL string
}

type VerifyRequest struct {
	Authority   string
	AmountToman int64
}

type VerifyResult struct {
	Paid      bool
	Reference string
	Code      int
}

type Provider interface {
	Name() string
	Create(ctx context.Context, req CreateRequest) (CreateResult, error)
	Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error)
}

// --- Test provider ----------------------------------------------------------

type TestProvider struct{}

func (TestProvider) Name() string { return "test" }

func (TestProvider) Create(ctx context.Context, req CreateRequest) (CreateResult, error) {
	return CreateResult{Authority: "test-" + req.PaymentID}, nil
}

func (TestProvider) Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error) {
	return VerifyResult{Paid: true, Reference: "TEST-" + req.Authority, Code: 100}, nil
}

// --- Zarinpal provider ------------------------------------------------------

type Zarinpal struct {
	BaseURL     string
	StartPayURL string
	MerchantID  string
	HTTP        *http.Client
}

func NewZarinpal(baseURL, startPayURL, merchantID string) *Zarinpal {
	return &Zarinpal{
		BaseURL:     strings.TrimRight(baseURL, "/"),
		StartPayURL: strings.TrimRight(startPayURL, "/"),
		MerchantID:  merchantID,
		HTTP:        &http.Client{Timeout: 15 * time.Second},
	}
}

func (z *Zarinpal) Name() string { return "zarinpal" }

type zarinpalEnvelope struct {
	Data   json.RawMessage `json:"data"`
	Errors json.RawMessage `json:"errors"`
}

func (z *Zarinpal) post(ctx context.Context, path string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, z.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := z.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("zarinpal %s: %w", path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("zarinpal %s: status %d: %s", path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var env zarinpalEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("zarinpal %s: invalid json", path)
	}
	if len(env.Data) == 0 || string(env.Data) == "null" || string(env.Data) == "[]" {
		return fmt.Errorf("zarinpal %s rejected: %s", path, strings.TrimSpace(string(env.Errors)))
	}
	return json.Unmarshal(env.Data, out)
}

// RialAmount converts Toman to Rial, which Zarinpal expects.
func RialAmount(toman int64) int64 { return toman * 10 }

func (z *Zarinpal) Create(ctx context.Context, req CreateRequest) (CreateResult, error) {
	var res CreateResult
	if z.MerchantID == "" {
		return res, errors.New("zarinpal merchant id missing")
	}
	payload := map[string]any{
		"merchant_id":  z.MerchantID,
		"amount":       RialAmount(req.AmountToman),
		"description":  req.Description,
		"callback_url": req.CallbackURL,
	}
	var data struct {
		Code      int    `json:"code"`
		Authority string `json:"authority"`
	}
	if err := z.post(ctx, "/pg/v4/payment/request.json", payload, &data); err != nil {
		return res, err
	}
	if data.Code != 100 || data.Authority == "" {
		return res, fmt.Errorf("zarinpal create failed with code %d", data.Code)
	}
	res.Authority = data.Authority
	res.PaymentURL = z.StartPayURL + "/" + data.Authority
	return res, nil
}

func (z *Zarinpal) Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error) {
	var res VerifyResult
	payload := map[string]any{
		"merchant_id": z.MerchantID,
		"amount":      RialAmount(req.AmountToman),
		"authority":   req.Authority,
	}
	var data struct {
		Code  int   `json:"code"`
		RefID int64 `json:"ref_id"`
	}
	if err := z.post(ctx, "/pg/v4/payment/verify.json", payload, &data); err != nil {
		return res, err
	}
	res.Code = data.Code
	res.Paid = data.Code == 100 || data.Code == 101
	res.Reference = fmt.Sprintf("%d", data.RefID)
	return res, nil
}

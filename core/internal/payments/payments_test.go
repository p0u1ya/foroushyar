package payments

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTestProvider(t *testing.T) {
	p := TestProvider{}
	c, err := p.Create(context.Background(), CreateRequest{PaymentID: "p1"})
	if err != nil || c.Authority != "test-p1" {
		t.Fatalf("create: %+v %v", c, err)
	}
	v, err := p.Verify(context.Background(), VerifyRequest{Authority: c.Authority})
	if err != nil || !v.Paid {
		t.Fatalf("verify: %+v %v", v, err)
	}
}

func TestZarinpalCreateAndVerify(t *testing.T) {
	var createAmount, verifyAmount float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch r.URL.Path {
		case "/pg/v4/payment/request.json":
			createAmount, _ = body["amount"].(float64)
			if body["merchant_id"] != "merchant-1" {
				t.Errorf("merchant id missing: %v", body)
			}
			_, _ = w.Write([]byte(`{"data":{"code":100,"authority":"A000000000000000000000000000001"},"errors":[]}`))
		case "/pg/v4/payment/verify.json":
			verifyAmount, _ = body["amount"].(float64)
			_, _ = w.Write([]byte(`{"data":{"code":100,"ref_id":987654},"errors":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	z := NewZarinpal(srv.URL, srv.URL+"/pg/StartPay", "merchant-1")
	c, err := z.Create(context.Background(), CreateRequest{PaymentID: "p1", AmountToman: 250000, Description: "سفارش", CallbackURL: "https://example.test/cb"})
	if err != nil {
		t.Fatal(err)
	}
	if c.Authority == "" || c.PaymentURL != srv.URL+"/pg/StartPay/A000000000000000000000000000001" {
		t.Fatalf("unexpected create: %+v", c)
	}
	if createAmount != 2500000 {
		t.Fatalf("amount must be sent in Rial, got %v", createAmount)
	}
	v, err := z.Verify(context.Background(), VerifyRequest{Authority: c.Authority, AmountToman: 250000})
	if err != nil || !v.Paid || v.Reference != "987654" || verifyAmount != 2500000 {
		t.Fatalf("verify: %+v amount=%v err=%v", v, verifyAmount, err)
	}
}

func TestZarinpalErrorEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[],"errors":{"code":-9,"message":"validation error"}}`))
	}))
	defer srv.Close()
	z := NewZarinpal(srv.URL, srv.URL, "m")
	if _, err := z.Create(context.Background(), CreateRequest{PaymentID: "p", AmountToman: 1000}); err == nil {
		t.Fatal("error envelope should fail")
	}
}

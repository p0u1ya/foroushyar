package api

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/jalali"
	"github.com/foroushyar/foroushyar/core/internal/payments"
)

var (
	errInvalidPaymentToken = errors.New("invalid payment token")
	errPaymentNotPayable   = errors.New("payment is not payable")
)

// completePayment finalizes a verified payment exactly once and moves the
// order and conversation to paid in a single transaction. A payment that
// arrives after the order expired is accepted only when the stock can be
// re-taken atomically; otherwise the money is recorded, the order stays
// cancelled and is flagged for the owner to review.
func (s *Server) completePayment(ctx context.Context, paymentID, token, reference string) (orderID string, already bool, needsReview bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", false, false, err
	}
	defer tx.Rollback(ctx)
	var businessID, status, storedToken string
	err = tx.QueryRow(ctx, `SELECT business_id,order_id,status,payment_token FROM payments WHERE id=$1 FOR UPDATE`, paymentID).
		Scan(&businessID, &orderID, &status, &storedToken)
	if dbNotFound(err) {
		return "", false, false, errNotFound
	}
	if err != nil {
		return "", false, false, err
	}
	if !auth.SafeEqual(storedToken, token) {
		return "", false, false, errInvalidPaymentToken
	}
	if status == "paid" {
		return orderID, true, false, nil
	}
	if status != "pending" && status != "cancelled" {
		return "", false, false, errPaymentNotPayable
	}
	now := s.now()

	var orderStatus, convID string
	err = tx.QueryRow(ctx, `SELECT status, conversation_id FROM orders WHERE id=$1 AND business_id=$2 FOR UPDATE`, orderID, businessID).Scan(&orderStatus, &convID)
	if dbNotFound(err) {
		return "", false, false, errNotFound
	}
	if err != nil {
		return "", false, false, err
	}
	late := orderStatus == "cancelled"
	if status == "cancelled" && !late {
		return "", false, false, errPaymentNotPayable
	}

	switch orderStatus {
	case "paid", "fulfilled":
		// Another payment already settled this order; record this one and stop.
		if _, err := tx.Exec(ctx, `UPDATE payments SET status='paid', paid_at=$2, reference=$3 WHERE id=$1`, paymentID, now, reference); err != nil {
			return "", false, false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", false, false, err
		}
		return orderID, true, false, nil
	case "pending_payment":
		// Normal path: stock is still held for this order.
	case "cancelled":
		// Late payment: the expiry sweep already returned the stock. Try to
		// take it again inside a savepoint, all-or-nothing.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return "", false, false, err
		}
		ok, err := retakeOrderStock(ctx, sp, businessID, orderID)
		if err != nil {
			_ = sp.Rollback(ctx)
			return "", false, false, err
		}
		if ok {
			if err := sp.Commit(ctx); err != nil {
				return "", false, false, err
			}
		} else {
			_ = sp.Rollback(ctx)
			needsReview = true
		}
	default:
		return "", false, false, errPaymentNotPayable
	}

	if _, err := tx.Exec(ctx, `UPDATE payments SET status='paid', paid_at=$2, reference=$3 WHERE id=$1`, paymentID, now, reference); err != nil {
		return "", false, false, err
	}

	if needsReview {
		// Money arrived after expiry and the goods are gone: keep the order
		// cancelled, flag it for the owner, tell the customer honestly.
		if _, err := tx.Exec(ctx, `UPDATE orders SET flagged_for_review=true, review_reason='paid_after_expiry_out_of_stock' WHERE id=$1 AND business_id=$2`, orderID, businessID); err != nil {
			return "", false, false, err
		}
		reviewMsg := "پرداخت شما دریافت شد، اما موجودی یکی از اقلام سفارش تمام شده است. همکاران ما برای هماهنگی یا بازگشت وجه با شما تماس می‌گیرند."
		if _, err := tx.Exec(ctx, insertOutboundMessageSQL, uuid.NewString(), businessID, convID, reviewMsg, "payment_review:"+orderID); err != nil {
			return "", false, false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", false, false, err
		}
		s.logEvent(ctx, businessID, convID, "", "payment_needs_review", "", map[string]any{"payment_id": paymentID, "order_id": orderID, "reference": reference})
		s.metrics.payments.WithLabelValues(s.pay.Name(), "needs_review").Inc()
		s.deliverByIdem(ctx, businessID, "payment_review:"+orderID)
		s.notifyPayment(ctx, businessID, convID, orderID, "payment_needs_review", "پرداخت پس از پایان مهلت — نیاز به بررسی",
			"موجودی کالا تمام شده است؛ سفارش لغو مانده و باید با مشتری هماهنگ کنید.")
		return orderID, false, true, nil
	}

	if _, err := tx.Exec(ctx, `UPDATE orders SET status='paid', paid_at=COALESCE(paid_at,$2), cancelled_at=NULL, flagged_for_review=false, review_reason='' WHERE id=$1 AND business_id=$3 AND status IN ('pending_payment','paid','cancelled')`, orderID, now, businessID); err != nil {
		return "", false, false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE conversations SET stage='paid', last_message_at=now() WHERE id=$1 AND business_id=$2`, convID, businessID); err != nil {
		return "", false, false, err
	}
	confirmation := "پرداخت شما با موفقیت تأیید شد ✅ سفارش شما نهایی شد و به‌زودی برای هماهنگی ارسال با شما تماس می‌گیریم."
	if _, err := tx.Exec(ctx, insertOutboundMessageSQL, uuid.NewString(), businessID, convID, confirmation, "payment_paid:"+orderID); err != nil {
		return "", false, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", false, false, err
	}
	s.logEvent(ctx, businessID, convID, "", "payment_paid", "", map[string]any{"payment_id": paymentID, "order_id": orderID, "reference": reference})
	if late {
		s.logEvent(ctx, businessID, convID, "", "order_reopened", "", map[string]any{"order_id": orderID})
	}
	s.metrics.payments.WithLabelValues(s.pay.Name(), "paid").Inc()
	s.deliverByIdem(ctx, businessID, "payment_paid:"+orderID)
	s.notifyPayment(ctx, businessID, convID, orderID, "payment_paid", "پرداخت انجام شد ✅",
		"سفارش پرداخت شد و آماده هماهنگی ارسال است.")
	return orderID, false, false, nil
}

// notifyPayment tells the owner about a payment outcome for one order.
func (s *Server) notifyPayment(ctx context.Context, businessID, convID, orderID, kind, title, detail string) {
	var contactName string
	var total int64
	_ = s.pool.QueryRow(ctx, `
		SELECT ct.name, o.total_toman FROM orders o
		JOIN conversations c ON c.id=o.conversation_id AND c.business_id=o.business_id
		JOIN contacts ct ON ct.id=c.contact_id AND ct.business_id=c.business_id
		WHERE o.id=$1 AND o.business_id=$2`, orderID, businessID).Scan(&contactName, &total)
	text := fmt.Sprintf("مشتری: %s\nسفارش %s — مبلغ %s\n%s", contactName, shortID(orderID), jalali.FormatToman(total), detail)
	s.notifyOwner(ctx, businessID, kind, kind+":"+orderID, title, text, s.panelConvURL(convID))
}

func (s *Server) handleTestPaymentComplete(w http.ResponseWriter, r *http.Request) {
	paymentID := urlParam(r, "paymentID")
	if _, err := uuid.Parse(paymentID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه پرداخت نامعتبر است")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &req); err != nil || strings.TrimSpace(req.Token) == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "توکن پرداخت لازم است")
		return
	}
	var testMode bool
	var provider string
	err := s.pool.QueryRow(r.Context(), `SELECT test_mode, provider FROM payments WHERE id=$1`, paymentID).Scan(&testMode, &provider)
	if dbNotFound(err) {
		writeErr(w, http.StatusNotFound, "not_found", "پرداخت یافت نشد")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت پرداخت")
		return
	}
	if !testMode || provider != "test" {
		writeErr(w, http.StatusForbidden, "not_test_payment", "این پرداخت آزمایشی نیست")
		return
	}
	orderID, already, needsReview, err := s.completePayment(r.Context(), paymentID, req.Token, "TEST-"+paymentID[:8])
	if err != nil {
		switch {
		case errors.Is(err, errInvalidPaymentToken):
			writeErr(w, http.StatusForbidden, "invalid_token", "توکن پرداخت نامعتبر است")
		case errors.Is(err, errNotFound):
			writeErr(w, http.StatusNotFound, "not_found", "پرداخت یافت نشد")
		case errors.Is(err, errPaymentNotPayable):
			writeErr(w, http.StatusConflict, "not_payable", "این پرداخت قابل تکمیل نیست")
		default:
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در تکمیل پرداخت")
		}
		return
	}
	message := "پرداخت با موفقیت انجام شد."
	if needsReview {
		message = "پرداخت دریافت شد، اما سفارش به دلیل اتمام موجودی نیاز به بررسی فروشنده دارد."
	}
	writeJSON(w, http.StatusOK, map[string]any{"paid": true, "order_id": orderID, "already_paid": already, "needs_review": needsReview, "message": message})
}

func (s *Server) handleZarinpalCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	paymentID, token, authority, status := q.Get("payment_id"), q.Get("token"), q.Get("Authority"), q.Get("Status")
	if _, err := uuid.Parse(paymentID); err != nil {
		s.renderPaymentResult(w, http.StatusBadRequest, false, "درخواست پرداخت نامعتبر است.")
		return
	}
	var storedToken, provider, payStatus string
	var amount int64
	err := s.pool.QueryRow(r.Context(), `SELECT payment_token,provider,status,amount_toman FROM payments WHERE id=$1`, paymentID).Scan(&storedToken, &provider, &payStatus, &amount)
	if err != nil || provider != "zarinpal" || !auth.SafeEqual(storedToken, token) {
		s.renderPaymentResult(w, http.StatusNotFound, false, "پرداخت یافت نشد یا توکن نامعتبر است.")
		return
	}
	if payStatus == "paid" {
		s.renderPaymentResult(w, http.StatusOK, true, "این پرداخت قبلاً با موفقیت تأیید شده است.")
		return
	}
	if status != "OK" || authority == "" {
		_, _ = s.pool.Exec(r.Context(), `UPDATE payments SET status='failed' WHERE id=$1 AND status='pending'`, paymentID)
		s.metrics.payments.WithLabelValues("zarinpal", "failed").Inc()
		s.renderPaymentResult(w, http.StatusOK, false, "پرداخت توسط شما لغو شد یا ناموفق بود. می‌توانید دوباره تلاش کنید.")
		return
	}
	vr, err := s.pay.Verify(r.Context(), payments.VerifyRequest{Authority: authority, AmountToman: amount})
	if err != nil || !vr.Paid {
		s.log.Error("zarinpal verify failed", "error", errString(err), "payment_id", paymentID)
		_, _ = s.pool.Exec(r.Context(), `UPDATE payments SET status='failed' WHERE id=$1 AND status='pending'`, paymentID)
		s.metrics.payments.WithLabelValues("zarinpal", "failed").Inc()
		s.renderPaymentResult(w, http.StatusOK, false, "تأیید پرداخت ناموفق بود. اگر مبلغی کسر شده، طی ۷۲ ساعت به حساب شما بازمی‌گردد.")
		return
	}
	_, _, needsReview, err := s.completePayment(r.Context(), paymentID, token, vr.Reference)
	if err != nil {
		s.log.Error("complete payment failed", "error", err.Error(), "payment_id", paymentID)
		s.renderPaymentResult(w, http.StatusInternalServerError, false, "خطا در ثبت پرداخت. با پشتیبانی تماس بگیرید.")
		return
	}
	if needsReview {
		s.renderPaymentResult(w, http.StatusOK, true, "پرداخت شما دریافت شد، اما موجودی سفارش تکمیل نشد و همکاران ما برای هماهنگی یا بازگشت وجه با شما تماس می‌گیرند.")
		return
	}
	s.renderPaymentResult(w, http.StatusOK, true, "پرداخت شما با موفقیت تأیید شد. از خرید شما سپاسگزاریم.")
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (s *Server) renderPaymentResult(w http.ResponseWriter, status int, ok bool, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	title := "پرداخت ناموفق"
	icon := "✕"
	color := "#b42318"
	if ok {
		title, icon, color = "پرداخت موفق", "✓", "#1c7c54"
	}
	_, _ = w.Write([]byte(`<!doctype html><html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>` + title + `</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f7f2e8;font-family:Vazirmatn,Tahoma,sans-serif;color:#1f2a37}.card{background:#fff;border:1px solid #eadfce;border-radius:24px;padding:36px 28px;max-width:420px;margin:20px;text-align:center;box-shadow:0 20px 50px rgba(31,42,55,.08)}.icon{width:64px;height:64px;border-radius:50%;display:grid;place-items:center;margin:0 auto 16px;font-size:30px;font-weight:800;color:#fff;background:` + color + `}h1{font-size:20px;margin:0 0 8px}p{color:#5b6674;line-height:1.9;margin:0}</style></head><body><div class="card"><div class="icon">` + icon + `</div><h1>` + title + `</h1><p>` + template.HTMLEscapeString(message) + `</p></div></body></html>`))
}

var paymentPageTmpl = template.Must(template.New("pay").Parse(`<!doctype html>
<html lang="fa" dir="rtl"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>پرداخت {{.BusinessName}} | فروش‌یار</title>
<style>
:root{--ink:#12202e;--cream:#f7f2e8;--gold:#e8a33d;--muted:#6b7480;--line:#eadfce}
*{box-sizing:border-box}body{margin:0;min-height:100vh;background:radial-gradient(circle at 15% 10%,#fff8ea 0,transparent 45%),var(--cream);font-family:Vazirmatn,Tahoma,sans-serif;color:#1f2a37;display:grid;place-items:center;padding:20px}
.card{width:100%;max-width:460px;background:#fff;border:1px solid var(--line);border-radius:26px;box-shadow:0 24px 60px rgba(31,42,55,.09);overflow:hidden}
.head{background:var(--ink);color:#fff;padding:22px 24px}.head small{color:#b9c6d2;font-size:12px}.head h1{margin:4px 0 0;font-size:19px}
.body{padding:24px}.amount{font-size:28px;font-weight:900;letter-spacing:-.5px;margin:6px 0 2px}.label{color:var(--muted);font-size:12.5px}
.rows{margin:18px 0;border-top:1px dashed var(--line);border-bottom:1px dashed var(--line);padding:12px 0;display:grid;gap:8px}.row{display:flex;justify-content:space-between;font-size:13.5px}.row span:first-child{color:var(--muted)}
.pay{width:100%;border:0;border-radius:15px;background:var(--gold);color:#1a1305;font:inherit;font-weight:800;font-size:15px;padding:14px;cursor:pointer;margin-top:8px}.pay:disabled{opacity:.6;cursor:wait}
.note{font-size:11.5px;color:var(--muted);line-height:1.9;margin-top:14px;text-align:center}.msg{margin-top:14px;padding:12px;border-radius:12px;font-size:13px;text-align:center;display:none}.msg.ok{display:block;background:#e7f6ee;color:#146c43}.msg.err{display:block;background:#fee4e2;color:#b42318}
.badge{display:inline-block;background:#fff3df;color:#8a5a12;border-radius:999px;padding:3px 10px;font-size:11px;font-weight:700;margin-top:10px}
</style></head><body>
<div class="card">
  <div class="head"><small>پرداخت امن فروشگاه</small><h1>{{.BusinessName}}</h1></div>
  <div class="body">
    <div class="label">مبلغ قابل پرداخت</div>
    <div class="amount">{{.AmountLabel}}</div>
    {{if .TestMode}}<div class="badge">حالت آزمایشی — هیچ پول واقعی جابه‌جا نمی‌شود</div>{{end}}
    <div class="rows">
      <div class="row"><span>شماره سفارش</span><span>{{.OrderShort}}</span></div>
      <div class="row"><span>درگاه</span><span>{{.ProviderLabel}}</span></div>
      <div class="row"><span>وضعیت</span><span>{{.StatusLabel}}</span></div>
    </div>
    {{if .Paid}}<div class="msg ok">این پرداخت با موفقیت انجام شده است. ✓</div>
    {{else if .TestMode}}<button class="pay" id="payBtn" type="button">پرداخت آزمایشی</button>
    {{else}}<div class="note">برای تکمیل پرداخت از لینک درگاه استفاده کنید.</div>{{end}}
    <div class="msg" id="msg"></div>
    <div class="note">این صفحه توسط فروش‌یار ایجاد شده است. اطلاعات کارت شما هرگز در اختیار فروشگاه قرار نمی‌گیرد.</div>
  </div>
</div>
<script>
(function(){var btn=document.getElementById("payBtn");if(!btn)return;btn.addEventListener("click",function(){btn.disabled=true;btn.textContent="در حال پردازش…";var msg=document.getElementById("msg");fetch("/api/public/payments/{{.PaymentID}}/complete",{method:"POST",headers:{"Content-Type":"application/json"},body:JSON.stringify({token:{{.TokenJSON}}})}).then(function(r){return r.json().then(function(d){return {ok:r.ok,d:d}})}).then(function(res){if(res.ok){msg.className="msg ok";msg.textContent="پرداخت با موفقیت انجام شد. ✓";btn.style.display="none"}else{msg.className="msg err";msg.textContent=(res.d&&res.d.error&&res.d.error.message)||"پرداخت ناموفق بود";btn.disabled=false;btn.textContent="تلاش دوباره"}}).catch(function(){msg.className="msg err";msg.textContent="ارتباط برقرار نشد";btn.disabled=false;btn.textContent="تلاش دوباره"})})})();
</script>
</body></html>`))

func (s *Server) handlePaymentPage(w http.ResponseWriter, r *http.Request) {
	paymentID := urlParam(r, "paymentID")
	if _, err := uuid.Parse(paymentID); err != nil {
		http.NotFound(w, r)
		return
	}
	token := r.URL.Query().Get("token")
	var businessName, storedToken, provider, status, orderID string
	var amount int64
	var testMode bool
	err := s.pool.QueryRow(r.Context(), `
		SELECT b.name, p.payment_token, p.provider, p.status, p.order_id, p.amount_toman, p.test_mode
		FROM payments p
		JOIN orders o ON o.id=p.order_id AND o.business_id=p.business_id
		JOIN businesses b ON b.id=p.business_id
		WHERE p.id=$1`, paymentID).Scan(&businessName, &storedToken, &provider, &status, &orderID, &amount, &testMode)
	if err != nil || !auth.SafeEqual(storedToken, token) {
		http.NotFound(w, r)
		return
	}
	providerLabel := "درگاه آزمایشی"
	if provider == "zarinpal" {
		providerLabel = "زرین‌پال"
	}
	statusLabels := map[string]string{"pending": "در انتظار پرداخت", "paid": "پرداخت‌شده", "failed": "ناموفق", "cancelled": "لغوشده"}
	orderShort := orderID
	if len(orderShort) > 8 {
		orderShort = orderShort[:8]
	}
	data := map[string]any{
		"BusinessName": businessName, "AmountLabel": jalali.FormatToman(amount), "TestMode": testMode,
		"ProviderLabel": providerLabel, "StatusLabel": statusLabels[status], "Paid": status == "paid",
		"PaymentID": paymentID, "TokenJSON": template.JS(`"` + token + `"`), "OrderShort": orderShort,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status == "failed" || status == "cancelled" {
		w.WriteHeader(http.StatusOK)
	}
	_ = paymentPageTmpl.Execute(w, data)
}

var _ = time.Now

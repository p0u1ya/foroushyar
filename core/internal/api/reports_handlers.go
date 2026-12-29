package api

import (
	"net/http"

	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

func (s *Server) handleReportsOverview(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	ctx := r.Context()
	byStage := map[string]int{"new": 0, "negotiating": 0, "order_placed": 0, "paid": 0, "lost": 0}
	byStatus := map[string]int{"bot": 0, "human": 0, "closed": 0}
	rows, err := s.pool.Query(ctx, `SELECT stage, count(*) FROM conversations WHERE business_id=$1 GROUP BY stage`, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در گزارش مراحل")
		return
	}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err == nil {
			byStage[k] = n
		}
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `SELECT status, count(*) FROM conversations WHERE business_id=$1 GROUP BY status`, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در گزارش وضعیت")
		return
	}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err == nil {
			byStatus[k] = n
		}
	}
	rows.Close()
	total := 0
	for _, n := range byStatus {
		total += n
	}
	converted := byStage["order_placed"] + byStage["paid"]
	rate := func(part, whole int) float64 {
		if whole == 0 {
			return 0
		}
		return float64(part) / float64(whole) * 100
	}

	var ordersTotal, ordersPaid, pendingDiscounts, followUps int
	var revenue int64
	_ = s.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status IN ('paid','fulfilled')), COALESCE(SUM(total_toman) FILTER (WHERE status IN ('paid','fulfilled')),0) FROM orders WHERE business_id=$1`, id.BusinessID).Scan(&ordersTotal, &ordersPaid, &revenue)
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM discount_requests WHERE business_id=$1 AND status='pending'`, id.BusinessID).Scan(&pendingDiscounts)
	_ = s.pool.QueryRow(ctx, `SELECT count(*) FROM follow_ups WHERE business_id=$1 AND sent_at > now() - interval '30 days'`, id.BusinessID).Scan(&followUps)

	type channelSales struct {
		Channel       string  `json:"channel"`
		Conversations int     `json:"conversations"`
		PaidOrders    int     `json:"paid_orders"`
		RevenueToman  int64   `json:"revenue_toman"`
		RevenueLabel  string  `json:"revenue_label"`
		SharePercent  float64 `json:"share_percent"`
	}
	sales := []channelSales{}
	rows, err = s.pool.Query(ctx, `
		SELECT ch.type, COUNT(DISTINCT c.id), COUNT(o.id), COALESCE(SUM(o.total_toman),0)
		FROM channels ch
		LEFT JOIN conversations c ON c.channel_id=ch.id AND c.business_id=ch.business_id
		LEFT JOIN orders o ON o.conversation_id=c.id AND o.business_id=ch.business_id AND o.status IN ('paid','fulfilled')
		WHERE ch.business_id=$1
		GROUP BY ch.type ORDER BY ch.type`, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در گزارش کانال‌ها")
		return
	}
	for rows.Next() {
		var cs channelSales
		if err := rows.Scan(&cs.Channel, &cs.Conversations, &cs.PaidOrders, &cs.RevenueToman); err != nil {
			continue
		}
		cs.RevenueLabel = jalali.FormatToman(cs.RevenueToman)
		if revenue > 0 {
			cs.SharePercent = float64(cs.RevenueToman) / float64(revenue) * 100
		}
		sales = append(sales, cs)
	}
	rows.Close()

	writeJSON(w, http.StatusOK, map[string]any{
		"total_conversations": total,
		"by_stage":            byStage,
		"by_status":           byStatus,
		"conversion_rate":     rate(converted, total),
		"paid_rate":           rate(byStage["paid"], total),
		"handoff_rate":        rate(byStatus["human"], total),
		"orders_total":        ordersTotal,
		"orders_paid":         ordersPaid,
		"revenue_toman":       revenue,
		"revenue_label":       jalali.FormatToman(revenue),
		"pending_discounts":   pendingDiscounts,
		"follow_ups_30d":      followUps,
		"sales_by_channel":    sales,
	})
}

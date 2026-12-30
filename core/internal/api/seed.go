package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/embedding"
	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

// Demo tenant identifiers. The owner password is never hard-coded: it comes
// from DEMO_OWNER_PASSWORD and the seed is only created when SEED_DEMO=true.
const (
	DemoEmail  = "demo@foroushyar.ir"
	DemoSlug   = "foroushyar-demo"
	DemoWebKey = "web_demo_foroushyar"
)

type seedItem struct {
	kind, name, desc string
	price            int64
	stock            int
	duration         int
}

// SeedDemo creates a realistic Persian demo tenant (catalog, channels, inbox,
// kanban, paid order and one pending discount) so the panel is useful
// immediately after `docker compose up`. It is a no-op if the tenant exists.
func (s *Server) SeedDemo(ctx context.Context) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM businesses WHERE slug=$1)`, DemoSlug).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	hash, err := auth.HashPassword(s.cfg.DemoOwnerPassword)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	businessID, ownerID := uuid.NewString(), uuid.NewString()
	if _, err := tx.Exec(ctx, `INSERT INTO businesses(id,name,slug) VALUES($1,$2,$3)`, businessID, "سالن و فروشگاه نمونه فروش‌یار", DemoSlug); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO users(id,business_id,email,name,role,password_hash) VALUES($1,$2,$3,$4,'owner',$5)`,
		ownerID, businessID, DemoEmail, "مدیر نمونه", hash); err != nil {
		return err
	}
	replies, _ := json.Marshal([]cannedReply{
		{Key: "greeting", Title: "خوش‌آمدگویی", Text: "سلام! 👋 به فروشگاه نمونه فروش‌یار خوش آمدید. برای معرفی محصولات، ثبت سفارش یا رزرو نوبت در خدمتم."},
		{Key: "follow_up", Title: "پیگیری مشتری سرد", Text: "سلام {{name}} عزیز! 👋 اگر هنوز سوالی دارید یا می‌خواهید سفارش یا نوبت شما را نهایی کنیم، همین‌جا در خدمتم."},
		{Key: "shipping", Title: "ارسال", Text: "ارسال در تهران ۱ تا ۲ روز کاری و برای شهرستان‌ها ۲ تا ۴ روز کاری پس از تأیید پرداخت انجام می‌شود."},
	})
	if _, err := tx.Exec(ctx, `
		INSERT INTO agent_settings(business_id,tone,discount_cap_percent,delivery_policy,canned_replies,follow_up_enabled,follow_up_delay_hours,follow_up_max_attempts,follow_up_max_per_24h,language)
		VALUES($1,'friendly',10,$2,$3::jsonb,true,24,2,1,'fa')`,
		businessID, "ارسال در تهران ۱ تا ۲ روز کاری و برای شهرستان‌ها ۲ تا ۴ روز کاری پس از تأیید پرداخت انجام می‌شود.", string(replies)); err != nil {
		return err
	}

	items := []seedItem{
		{"product", "کرم آبرسان صورت نایسین", "کرم مرطوب‌کننده صورت با نیاسینامید ۵٪ برای پوست خشک و معمولی، حجم ۵۰ میلی‌لیتر", 320000, 14, 0},
		{"product", "سرم ویتامین سی روشن‌کننده", "سرم روشن‌کننده و ضدلک با ویتامین سی ۱۵٪، مناسب استفاده شبانه، حجم ۳۰ میلی‌لیتر", 480000, 8, 0},
		{"product", "شامپو تقویت‌کننده ضد ریزش", "شامپو ملایم تقویت‌کننده ریشه مو با عصاره گیاهی، حجم ۲۵۰ میلی‌لیتر", 265000, 20, 0},
		{"product", "ماسک مو کراتینه", "ماسک ترمیم‌کننده موهای آسیب‌دیده و رنگ‌شده، حجم ۳۰۰ میلی‌لیتر", 390000, 5, 0},
		{"product", "رژ لب مات مخملی", "رژ لب مات با ماندگاری بالا، رنگ قرمز کلاسیک", 210000, 0, 0},
		{"product", "عطر زنانه گل رز", "ادوپرفیوم زنانه با رایحه گل رز و مشک سفید، حجم ۵۰ میلی‌لیتر", 1250000, 6, 0},
		{"service", "مشاوره تخصصی پوست", "جلسه ۳۰ دقیقه‌ای حضوری با کارشناس پوست برای انتخاب روتین مناسب", 150000, 0, 30},
		{"service", "پاکسازی صورت دیپ", "پاکسازی عمیق پوست با بخور و ماسک آرام‌بخش، مناسب پوست چرب و مختلط", 850000, 0, 60},
		{"service", "لیفت و رنگ ابرو", "لیفت و فرم‌دهی ابرو همراه با رنگ تخصصی", 350000, 0, 45},
		{"service", "کاشت ناخن", "کاشت ناخن ژله‌ای با طراحی ساده، مدت حدود ۹۰ دقیقه", 900000, 0, 90},
	}
	itemIDs := make([]string, len(items))
	for i, it := range items {
		id := uuid.NewString()
		itemIDs[i] = id
		vec := embedding.VectorLiteral(embedding.Embed(it.kind + " " + it.name + " " + it.desc))
		var stock, duration any
		if it.kind == "product" {
			stock = it.stock
		} else {
			duration = it.duration
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO catalog_items(id,business_id,kind,name,description,price_toman,stock,duration_minutes,photo_url,active,embedding,requires_shipping)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,'',$9,$10::vector,$11)`,
			id, businessID, it.kind, it.name, it.desc, it.price, stock, duration, true, vec, it.kind == "product"); err != nil {
			return err
		}
	}
	webChannelID := uuid.NewString()
	if _, err := tx.Exec(ctx, `INSERT INTO channels(id,business_id,type,name,public_key) VALUES($1,$2,'web','چت وب‌سایت',$3)`, webChannelID, businessID, DemoWebKey); err != nil {
		return err
	}
	now := s.now()

	// Helper closures for demo conversations.
	newConversation := func(name, external, status, stage, summary string) (string, string, error) {
		contactID := uuid.NewString()
		if _, err := tx.Exec(ctx, `INSERT INTO contacts(id,business_id,channel_id,external_id,name) VALUES($1,$2,$3,$4,$5)`, contactID, businessID, webChannelID, external, name); err != nil {
			return "", "", err
		}
		convID := uuid.NewString()
		if _, err := tx.Exec(ctx, `
			INSERT INTO conversations(id,business_id,contact_id,channel_id,status,stage,summary,last_inbound_at,last_message_at,created_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$8,$8)`, convID, businessID, contactID, webChannelID, status, stage, summary, now.Add(-6*time.Hour)); err != nil {
			return "", "", err
		}
		return contactID, convID, nil
	}
	addMessage := func(convID, direction, sender, content string, at time.Time, idem string) (string, error) {
		id := uuid.NewString()
		var idemArg any
		if idem != "" {
			idemArg = idem
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO messages(id,business_id,conversation_id,direction,sender,content,kind,idempotency_key,delivery_status,created_at)
			VALUES($1,$2,$3,$4,$5,$6,'text',$7,'sent',$8)`, id, businessID, convID, direction, sender, content, idemArg, at)
		return id, err
	}

	// 1) Sara — negotiating, with a pending above-cap discount request.
	_, saraConv, err := newConversation("سارا محمدی", "web:demo-sara-0001", "bot", "negotiating", "")
	if err != nil {
		return err
	}
	_, _ = addMessage(saraConv, "inbound", "customer", "سلام، قیمت کرم آبرسان صورت چنده؟", now.Add(-5*time.Hour), "")
	_, _ = addMessage(saraConv, "outbound", "agent", "سلام! کرم آبرسان صورت نایسین ۳۲۰٬۰۰۰ تومان است و ۱۴ عدد موجودی دارد. برایتان به سبد خرید اضافه کنم؟", now.Add(-5*time.Hour+15*time.Second), "seed:sara:1")
	_, _ = addMessage(saraConv, "inbound", "customer", "دو تا می‌خوام، اگر ۱۵ درصد تخفیف بدید همین الان سفارش می‌دم.", now.Add(-4*time.Hour), "")
	_, _ = addMessage(saraConv, "outbound", "agent", "این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم.", now.Add(-4*time.Hour+20*time.Second), "seed:sara:2")
	if _, err := tx.Exec(ctx, `
		INSERT INTO discount_requests(id,business_id,conversation_id,requested_percent,reason,status,customer_safe_message,created_at)
		VALUES($1,$2,$3,15,'مشتری برای خرید دو عددی درخواست تخفیف داده است.','pending','این مورد نیاز به تأیید مدیر فروشگاه دارد. نتیجه را به شما اطلاع می‌دهم.',$4)`,
		uuid.NewString(), businessID, saraConv, now.Add(-4*time.Hour+21*time.Second)); err != nil {
		return err
	}

	// 2) Ali — handed off to a human with context summary.
	_, aliConv, err := newConversation("علی رضایی", "web:demo-ali-0002", "human", "negotiating", "مشتری درباره موجودی عطر زنانه گل رز و امکان ارسال به کرج سوال دارد؛ نیاز به بررسی موجودی انبار و هزینه ارسال دارد.")
	if err != nil {
		return err
	}
	_, _ = addMessage(aliConv, "inbound", "customer", "سلام، عطر گل رز موجوده؟ به کرج هم ارسال دارید؟", now.Add(-3*time.Hour), "")
	_, _ = addMessage(aliConv, "outbound", "agent", "برای اطمینان از موجودی و شرایط ارسال به کرج، همکارم بررسی می‌کند و همین‌جا پاسخ می‌دهد.", now.Add(-3*time.Hour+25*time.Second), "seed:ali:1")

	// 3) Negar — paid order, drives revenue and conversion reports.
	negarContact, negarConv, err := newConversation("نگار احمدی", "web:demo-negar-0003", "bot", "paid", "سفارش دو عدد کرم آبرسان پرداخت شده است.")
	if err != nil {
		return err
	}
	_, _ = addMessage(negarConv, "inbound", "customer", "سلام، دو عدد کرم آبرسان صورت می‌خوام.", now.Add(-2*time.Hour), "")
	_, _ = addMessage(negarConv, "outbound", "agent", "سلام! دو عدد کرم آبرسان صورت نایسین می‌شود ۶۴۰٬۰۰۰ تومان. سفارش را ثبت کردم؛ لینک پرداخت برایتان ارسال شد.", now.Add(-2*time.Hour+30*time.Second), "seed:negar:1")
	_, _ = addMessage(negarConv, "outbound", "agent", "پرداخت شما با موفقیت تأیید شد ✅ سفارش شما نهایی شد و به‌زودی برای هماهنگی ارسال با شما تماس می‌گیریم.", now.Add(-110*time.Minute), "seed:negar:2")
	cartID, orderID := uuid.NewString(), uuid.NewString()
	if _, err := tx.Exec(ctx, `INSERT INTO carts(id,business_id,conversation_id,status,created_at,updated_at) VALUES($1,$2,$3,'converted',$4,$4)`, cartID, businessID, negarConv, now.Add(-115*time.Minute)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO orders(id,business_id,conversation_id,contact_id,cart_id,status,subtotal_toman,discount_percent,discount_toman,total_toman,created_at,paid_at)
		VALUES($1,$2,$3,$4,$5,'paid',640000,0,0,640000,$6,$7)`, orderID, businessID, negarConv, negarContact, cartID, now.Add(-115*time.Minute), now.Add(-110*time.Minute)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO order_items(id,business_id,order_id,catalog_item_id,name,quantity,unit_price_toman,line_total_toman) VALUES($1,$2,$3,$4,$5,2,320000,640000)`,
		uuid.NewString(), businessID, orderID, itemIDs[0], "کرم آبرسان صورت نایسین"); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO payments(id,business_id,order_id,provider,amount_toman,status,authority,reference,payment_token,payment_url,test_mode,created_at,paid_at) VALUES($1,$2,$3,'test',640000,'paid','test-seed','TEST-SEED',$4,'',true,$5,$6)`,
		uuid.NewString(), businessID, orderID, uuid.NewString(), now.Add(-112*time.Minute), now.Add(-110*time.Minute)); err != nil {
		return err
	}

	// 4) Zahra — brand new, waiting for the bot's first reply.
	_, zahraConv, err := newConversation("زهرا حسینی", "web:demo-zahra-0004", "bot", "new", "")
	if err != nil {
		return err
	}
	_, _ = addMessage(zahraConv, "inbound", "customer", "سلام، برای پاکسازی صورت چه ساعاتی نوبت خالی دارید؟", now.Add(-12*time.Minute), "")

	// 5) Reza — lost.
	_, rezaConv, err := newConversation("رضا نوری", "web:demo-reza-0005", "bot", "lost", "مشتری قیمت را مناسب ندانست و خرید را پیگیری نکرد.")
	if err != nil {
		return err
	}
	_, _ = addMessage(rezaConv, "inbound", "customer", "قیمت عطر یک میلیون و دویست و پنجاه هزار تومانه؟", now.Add(-26*time.Hour), "")
	_, _ = addMessage(rezaConv, "outbound", "agent", "بله، عطر زنانه گل رز ۱٬۲۵۰٬۰۰۰ تومان است و ۶ عدد موجودی دارد.", now.Add(-26*time.Hour+20*time.Second), "seed:reza:1")

	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.log.Info("demo tenant seeded", "email", DemoEmail, "web_key", DemoWebKey, "today", jalali.FormatDate(now))
	return nil
}

var _ = fmt.Sprintf
var _ = strings.TrimSpace

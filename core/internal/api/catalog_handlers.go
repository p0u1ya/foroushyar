package api

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/embedding"
	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

type catalogItemDTO struct {
	ID              string    `json:"id"`
	Kind            string    `json:"kind"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	PriceToman      int64     `json:"price_toman"`
	PriceLabel      string    `json:"price_label"`
	Stock           *int      `json:"stock"`
	InStock         bool      `json:"in_stock"`
	DurationMinutes *int      `json:"duration_minutes"`
	PhotoURL        string    `json:"photo_url"`
	Active          bool      `json:"active"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type catalogInput struct {
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	PriceToman      int64  `json:"price_toman"`
	Stock           *int   `json:"stock"`
	DurationMinutes *int   `json:"duration_minutes"`
	PhotoURL        string `json:"photo_url"`
	Active          *bool  `json:"active"`
}

func validateCatalogInput(in *catalogInput) error {
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.PhotoURL = strings.TrimSpace(in.PhotoURL)
	if in.Kind != "product" && in.Kind != "service" {
		return errors.New("نوع باید product یا service باشد")
	}
	if n := len([]rune(in.Name)); n < 1 || n > 200 {
		return errors.New("نام باید بین ۱ تا ۲۰۰ کاراکتر باشد")
	}
	if len([]rune(in.Description)) > 4000 {
		return errors.New("توضیحات حداکثر ۴۰۰۰ کاراکتر است")
	}
	if in.PriceToman < 0 || in.PriceToman > 1_000_000_000_000 {
		return errors.New("قیمت باید عددی نامنفی و منطقی باشد")
	}
	if in.PhotoURL != "" {
		if len(in.PhotoURL) > 1000 || (!strings.HasPrefix(in.PhotoURL, "https://") && !strings.HasPrefix(in.PhotoURL, "http://")) {
			return errors.New("آدرس عکس باید با http یا https شروع شود")
		}
	}
	if in.Kind == "product" {
		if in.Stock == nil || *in.Stock < 0 || *in.Stock > 1_000_000 {
			return errors.New("برای محصول، موجودی نامنفی لازم است")
		}
		in.DurationMinutes = nil
	} else {
		if in.DurationMinutes == nil || *in.DurationMinutes < 5 || *in.DurationMinutes > 720 {
			return errors.New("برای خدمت، مدت زمان بین ۵ تا ۷۲۰ دقیقه لازم است")
		}
		in.Stock = nil
	}
	return nil
}

func (in catalogInput) embeddingText() string {
	kind := "محصول"
	if in.Kind == "service" {
		kind = "خدمت"
	}
	return kind + " " + in.Name + " " + in.Description
}

func scanCatalogItem(row interface{ Scan(...any) error }) (catalogItemDTO, error) {
	var it catalogItemDTO
	err := row.Scan(&it.ID, &it.Kind, &it.Name, &it.Description, &it.PriceToman, &it.Stock, &it.DurationMinutes, &it.PhotoURL, &it.Active, &it.CreatedAt, &it.UpdatedAt)
	if err != nil {
		return it, err
	}
	it.PriceLabel = jalali.FormatToman(it.PriceToman)
	it.InStock = it.Stock == nil || *it.Stock > 0
	return it, nil
}

const catalogColumns = `id,kind,name,description,price_toman,stock,duration_minutes,photo_url,active,created_at,updated_at`

func (s *Server) handleListCatalog(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	kind := r.URL.Query().Get("kind")
	active := r.URL.Query().Get("active")
	where := []string{"business_id=$1"}
	args := []any{id.BusinessID}
	add := func(cond string, val any) {
		args = append(args, val)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if q != "" {
		args = append(args, "%"+q+"%")
		p := fmt.Sprintf("$%d", len(args))
		where = append(where, fmt.Sprintf("(name ILIKE %s OR description ILIKE %s)", p, p))
	}
	if kind == "product" || kind == "service" {
		add("kind = $%d", kind)
	}
	if active == "true" || active == "false" {
		add("active = $%d", active == "true")
	}
	rows, err := s.pool.Query(r.Context(), `SELECT `+catalogColumns+` FROM catalog_items WHERE `+strings.Join(where, " AND ")+` ORDER BY active DESC, created_at DESC LIMIT 500`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت کاتالوگ")
		return
	}
	defer rows.Close()
	items := []catalogItemDTO{}
	for rows.Next() {
		it, err := scanCatalogItem(rows)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در خواندن کاتالوگ")
			return
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "count": len(items)})
}

func (s *Server) handleCreateCatalogItem(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	var in catalogInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	if err := validateCatalogInput(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	itemID := uuid.NewString()
	vec := embedding.VectorLiteral(embedding.Embed(in.embeddingText()))
	it, err := scanCatalogItem(s.pool.QueryRow(r.Context(), `
		INSERT INTO catalog_items(id,business_id,kind,name,description,price_toman,stock,duration_minutes,photo_url,active,embedding,requires_shipping)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::vector,$12)
		RETURNING `+catalogColumns,
		itemID, id.BusinessID, in.Kind, in.Name, in.Description, in.PriceToman, in.Stock, in.DurationMinutes, in.PhotoURL, active, vec, in.Kind == "product"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد آیتم کاتالوگ")
		return
	}
	writeJSON(w, http.StatusCreated, it)
}

func (s *Server) handleUpdateCatalogItem(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	itemID := urlParam(r, "id")
	if _, err := uuid.Parse(itemID); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "شناسه نامعتبر است")
		return
	}
	var in catalogInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	if err := validateCatalogInput(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_input", err.Error())
		return
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	vec := embedding.VectorLiteral(embedding.Embed(in.embeddingText()))
	it, err := scanCatalogItem(s.pool.QueryRow(r.Context(), `
		UPDATE catalog_items SET kind=$3,name=$4,description=$5,price_toman=$6,stock=$7,duration_minutes=$8,photo_url=$9,active=$10,embedding=$11::vector,requires_shipping=$12,updated_at=now()
		WHERE id=$1 AND business_id=$2
		RETURNING `+catalogColumns,
		itemID, id.BusinessID, in.Kind, in.Name, in.Description, in.PriceToman, in.Stock, in.DurationMinutes, in.PhotoURL, active, vec, in.Kind == "product"))
	if err != nil {
		if dbNotFound(err) {
			writeErr(w, http.StatusNotFound, "not_found", "آیتم کاتالوگ یافت نشد")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ویرایش آیتم کاتالوگ")
		return
	}
	writeJSON(w, http.StatusOK, it)
}

// handleDeleteCatalogItem archives an item instead of deleting it, preserving
// historical orders and open carts.
func (s *Server) handleDeleteCatalogItem(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	itemID := urlParam(r, "id")
	tag, err := s.pool.Exec(r.Context(), `UPDATE catalog_items SET active=false, updated_at=now() WHERE id=$1 AND business_id=$2`, itemID, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در آرشیو آیتم")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "not_found", "آیتم کاتالوگ یافت نشد")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type importRowError struct {
	Row     int    `json:"row"`
	Message string `json:"message"`
}

func normalizeCSVHeader(h string) string {
	h = strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))
	h = strings.ToLower(h)
	switch h {
	case "نوع":
		return "kind"
	case "نام":
		return "name"
	case "توضیحات":
		return "description"
	case "قیمت", "قیمت_تومان", "قیمت تومان":
		return "price_toman"
	case "موجودی":
		return "stock"
	case "مدت", "مدت_دقیقه", "مدت دقیقه":
		return "duration_minutes"
	case "عکس", "تصویر", "آدرس عکس":
		return "photo_url"
	case "فعال":
		return "active"
	}
	return h
}

func parseCSVBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "true", "1", "yes", "y", "فعال", "بله":
		return true, nil
	case "false", "0", "no", "n", "غیرفعال", "خیر":
		return false, nil
	}
	return false, fmt.Errorf("مقدار فعال نامعتبر: %q", s)
}

func parseCSVInt(s string) (int, error) {
	s = strings.ReplaceAll(jalali.NormalizeDigits(strings.TrimSpace(s)), ",", "")
	s = strings.ReplaceAll(s, "٬", "")
	s = strings.ReplaceAll(s, "،", "")
	return strconv.Atoi(s)
}

func parseCSVPrice(s string) (int64, error) {
	s = strings.ReplaceAll(jalali.NormalizeDigits(strings.TrimSpace(s)), ",", "")
	s = strings.ReplaceAll(s, "٬", "")
	s = strings.ReplaceAll(s, "،", "")
	s = strings.ReplaceAll(s, "تومان", "")
	s = strings.ReplaceAll(s, "تومن", "")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("قیمت خالی است")
	}
	return strconv.ParseInt(s, 10, 64)
}

func (s *Server) handleImportCatalog(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	var reader io.Reader
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "فایل ارسالی نامعتبر یا بزرگ‌تر از ۵ مگابایت است")
			return
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "فیلد file ارسال نشده است")
			return
		}
		defer f.Close()
		reader = f
	} else {
		reader = http.MaxBytesReader(w, r.Body, 5<<20)
	}
	cr := csv.NewReader(reader)
	cr.FieldsPerRecord = -1
	cr.LazyQuotes = true
	header, err := cr.Read()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_csv", "هدر CSV خوانده نشد")
		return
	}
	cols := make(map[string]int, len(header))
	for i, h := range header {
		cols[normalizeCSVHeader(h)] = i
	}
	for _, req := range []string{"kind", "name", "price_toman"} {
		if _, ok := cols[req]; !ok {
			writeErr(w, http.StatusBadRequest, "invalid_csv", "ستون‌های الزامی: kind, name, price_toman")
			return
		}
	}
	get := func(rec []string, key string) string {
		i, ok := cols[key]
		if !ok || i >= len(rec) {
			return ""
		}
		return rec[i]
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در پایگاه داده")
		return
	}
	defer tx.Rollback(ctx)

	imported, failed, total := 0, 0, 0
	errs := []importRowError{}
	rowNum := 1
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		rowNum++
		if err != nil {
			failed++
			errs = append(errs, importRowError{Row: rowNum, Message: "ساختار ردیف نامعتبر است"})
			continue
		}
		total++
		if total > 2000 {
			writeErr(w, http.StatusBadRequest, "too_many_rows", "حداکثر ۲۰۰۰ ردیف در هر ورود مجاز است")
			return
		}
		empty := true
		for _, c := range rec {
			if strings.TrimSpace(c) != "" {
				empty = false
				break
			}
		}
		if empty {
			continue
		}
		kindRaw := strings.ToLower(strings.TrimSpace(get(rec, "kind")))
		switch kindRaw {
		case "محصول":
			kindRaw = "product"
		case "خدمت", "سرویس":
			kindRaw = "service"
		}
		price, perr := parseCSVPrice(get(rec, "price_toman"))
		if perr != nil {
			failed++
			errs = append(errs, importRowError{Row: rowNum, Message: "قیمت نامعتبر است"})
			continue
		}
		in := catalogInput{Kind: kindRaw, Name: get(rec, "name"), Description: get(rec, "description"), PriceToman: price, PhotoURL: get(rec, "photo_url")}
		if v := strings.TrimSpace(get(rec, "stock")); v != "" {
			n, e := parseCSVInt(v)
			if e != nil {
				failed++
				errs = append(errs, importRowError{Row: rowNum, Message: "موجودی نامعتبر است"})
				continue
			}
			in.Stock = &n
		}
		if v := strings.TrimSpace(get(rec, "duration_minutes")); v != "" {
			n, e := parseCSVInt(v)
			if e != nil {
				failed++
				errs = append(errs, importRowError{Row: rowNum, Message: "مدت زمان نامعتبر است"})
				continue
			}
			in.DurationMinutes = &n
		}
		active := true
		if v := strings.TrimSpace(get(rec, "active")); v != "" {
			b, e := parseCSVBool(v)
			if e != nil {
				failed++
				errs = append(errs, importRowError{Row: rowNum, Message: e.Error()})
				continue
			}
			active = b
		}
		if err := validateCatalogInput(&in); err != nil {
			failed++
			errs = append(errs, importRowError{Row: rowNum, Message: err.Error()})
			continue
		}
		vec := embedding.VectorLiteral(embedding.Embed(in.embeddingText()))
		if _, err := tx.Exec(ctx, `
			INSERT INTO catalog_items(id,business_id,kind,name,description,price_toman,stock,duration_minutes,photo_url,active,embedding,requires_shipping)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11::vector,$12)`,
			uuid.NewString(), id.BusinessID, in.Kind, in.Name, in.Description, in.PriceToman, in.Stock, in.DurationMinutes, in.PhotoURL, active, vec, in.Kind == "product"); err != nil {
			failed++
			errs = append(errs, importRowError{Row: rowNum, Message: "خطا در ذخیره ردیف"})
			continue
		}
		imported++
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت واردات")
		return
	}
	if len(errs) > 100 {
		errs = errs[:100]
	}
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported, "failed": failed, "errors": errs})
}

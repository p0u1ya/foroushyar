package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/foroushyar/foroushyar/core/internal/auth"
	"github.com/foroushyar/foroushyar/core/internal/jalali"
)

const defaultFollowUpCanned = `[{"key":"follow_up","title":"پیگیری مشتری سرد","text":"سلام! 👋 اگر هنوز سوالی دارید یا می‌خواهید سفارش یا نوبت شما را نهایی کنیم، همین‌جا در خدمتم."}]`

type authUserDTO struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

type businessDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

func (s *Server) issueToken(userID, businessID, role, email string) (string, error) {
	return auth.SignUserToken(s.cfg.JWTSecret, auth.UserClaims{Sub: userID, Bid: businessID, Role: role, Email: email}, s.cfg.AccessTokenTTL, s.now())
}

func (s *Server) handleSignup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BusinessName string `json:"business_name"`
		Name         string `json:"name"`
		Email        string `json:"email"`
		Password     string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	req.BusinessName = strings.TrimSpace(req.BusinessName)
	req.Name = strings.TrimSpace(req.Name)
	req.Email = normalizeEmail(req.Email)
	if len([]rune(req.BusinessName)) < 2 || len([]rune(req.BusinessName)) > 120 {
		writeErr(w, http.StatusBadRequest, "invalid_business_name", "نام کسب‌وکار باید بین ۲ تا ۱۲۰ کاراکتر باشد")
		return
	}
	if len([]rune(req.Name)) < 2 || len([]rune(req.Name)) > 100 {
		writeErr(w, http.StatusBadRequest, "invalid_name", "نام شما باید بین ۲ تا ۱۰۰ کاراکتر باشد")
		return
	}
	if !validEmail(req.Email) {
		writeErr(w, http.StatusBadRequest, "invalid_email", "ایمیل معتبر نیست")
		return
	}
	if len(req.Password) < 8 || len(req.Password) > 200 {
		writeErr(w, http.StatusBadRequest, "weak_password", "رمز عبور باید حداقل ۸ کاراکتر باشد")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در پردازش رمز عبور")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ارتباط با پایگاه داده")
		return
	}
	defer tx.Rollback(ctx)

	businessID, userID, channelID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	slug := slugify(req.BusinessName)
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM businesses WHERE slug=$1)`, slug).Scan(&exists); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در پایگاه داده")
		return
	}
	if exists {
		slug = slug + "-" + auth.RandomToken(2)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO businesses(id,name,slug) VALUES($1,$2,$3)`, businessID, req.BusinessName, slug); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد کسب‌وکار")
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO users(id,business_id,email,name,role,password_hash) VALUES($1,$2,$3,$4,'owner',$5)`,
		userID, businessID, req.Email, req.Name, hash); err != nil {
		if isUniqueViolation(err) {
			writeErr(w, http.StatusConflict, "email_taken", "این ایمیل قبلاً ثبت شده است")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد کاربر")
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO agent_settings(business_id,canned_replies) VALUES($1,$2::jsonb)`, businessID, defaultFollowUpCanned); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد تنظیمات")
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO channels(id,business_id,type,name,public_key) VALUES($1,$2,'web',$3,$4)`,
		channelID, businessID, "چت وب‌سایت", "web_"+auth.RandomToken(16)); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد کانال وب")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ثبت اطلاعات")
		return
	}
	token, err := s.issueToken(userID, businessID, "owner", req.Email)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در صدور توکن")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":    token,
		"user":     authUserDTO{ID: userID, Name: req.Name, Email: req.Email, Role: "owner"},
		"business": businessDTO{ID: businessID, Name: req.BusinessName, Slug: slug},
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	email := normalizeEmail(req.Email)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	var id, businessID, name, role, hash, businessName, slug string
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.business_id, u.name, u.role, u.password_hash, b.name, b.slug
		FROM users u JOIN businesses b ON b.id = u.business_id
		WHERE lower(u.email) = $1`, email).Scan(&id, &businessID, &name, &role, &hash, &businessName, &slug)
	if err != nil || !auth.CheckPassword(hash, req.Password) {
		writeErr(w, http.StatusUnauthorized, "invalid_credentials", "ایمیل یا رمز عبور نادرست است")
		return
	}
	token, err := s.issueToken(id, businessID, role, email)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در صدور توکن")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":    token,
		"user":     authUserDTO{ID: id, Name: name, Email: email, Role: role},
		"business": businessDTO{ID: businessID, Name: businessName, Slug: slug},
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	var u authUserDTO
	var b businessDTO
	err := s.pool.QueryRow(r.Context(), `
		SELECT u.id, u.name, u.email, u.role, b.id, b.name, b.slug
		FROM users u JOIN businesses b ON b.id=u.business_id
		WHERE u.id=$1 AND u.business_id=$2`, id.UserID, id.BusinessID).Scan(&u.ID, &u.Name, &u.Email, &u.Role, &b.ID, &b.Name, &b.Slug)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found", "کاربر یافت نشد")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "business": b, "today_jalali": jalali.FormatDate(s.now())})
}

type teamMemberDTO struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

func (s *Server) handleListTeam(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	rows, err := s.pool.Query(r.Context(), `SELECT id,name,email,role,created_at FROM users WHERE business_id=$1 ORDER BY created_at`, id.BusinessID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت اعضا")
		return
	}
	defer rows.Close()
	out := []teamMemberDTO{}
	for rows.Next() {
		var m teamMemberDTO
		if err := rows.Scan(&m.ID, &m.Name, &m.Email, &m.Role, &m.CreatedAt); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در دریافت اعضا")
			return
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": out})
}

func (s *Server) handleCreateTeamMember(w http.ResponseWriter, r *http.Request) {
	id, _ := identityFrom(r.Context())
	var req struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "درخواست نامعتبر است")
		return
	}
	req.Name, req.Email = strings.TrimSpace(req.Name), normalizeEmail(req.Email)
	if req.Role != "operator" && req.Role != "owner" {
		writeErr(w, http.StatusBadRequest, "invalid_role", "نقش باید operator یا owner باشد")
		return
	}
	if len([]rune(req.Name)) < 2 || !validEmail(req.Email) || len(req.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "invalid_input", "نام، ایمیل و رمز عبور (حداقل ۸ کاراکتر) را درست وارد کنید")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در پردازش رمز")
		return
	}
	memberID := uuid.NewString()
	_, err = s.pool.Exec(r.Context(), `INSERT INTO users(id,business_id,email,name,role,password_hash) VALUES($1,$2,$3,$4,$5,$6)`,
		memberID, id.BusinessID, req.Email, req.Name, req.Role, hash)
	if err != nil {
		if isUniqueViolation(err) {
			writeErr(w, http.StatusConflict, "email_taken", "این ایمیل قبلاً ثبت شده است")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal_error", "خطا در ایجاد کاربر")
		return
	}
	writeJSON(w, http.StatusCreated, teamMemberDTO{ID: memberID, Name: req.Name, Email: req.Email, Role: req.Role, CreatedAt: s.now()})
}

// requireURLParam is a tiny helper for chi URL params used across handlers.
func urlParam(r *http.Request, key string) string { return chi.URLParam(r, key) }

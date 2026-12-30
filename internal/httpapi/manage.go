package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"pumpflow/internal/auth"
)

func pathID(r *http.Request) (int64, error) { return strconv.ParseInt(r.PathValue("id"), 10, 64) }
func (a *API) productUpdate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, e := pathID(r)
	var v struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if e != nil || id <= 0 {
		failure(w, 400, "invalid product")
		return
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if v.Name == "" || len(v.Name) > 100 {
		failure(w, 400, "valid product name required")
		return
	}
	tx, e := a.DB.Begin(r.Context())
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(r.Context())
	tag, e := tx.Exec(r.Context(), "UPDATE products SET name=$1,enabled=$2 WHERE id=$3", v.Name, v.Enabled, id)
	if e != nil || tag.RowsAffected() != 1 {
		failure(w, 400, "product not found or name already exists")
		return
	}
	_, e = tx.Exec(r.Context(), "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id,details) VALUES($1,'update','product',$2,jsonb_build_object('name',$3::text,'enabled',$4::boolean))", u.ID, id, v.Name, v.Enabled)
	if e == nil {
		e = tx.Commit(r.Context())
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
func (a *API) nozzleUpdate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, e := pathID(r)
	var v struct {
		Identifier string `json:"identifier"`
		Name       string `json:"name"`
		ProductID  int64  `json:"product_id"`
		Enabled    bool   `json:"enabled"`
	}
	if e != nil || id <= 0 {
		failure(w, 400, "invalid nozzle")
		return
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	v.Identifier = strings.TrimSpace(v.Identifier)
	if v.Name == "" || v.Identifier == "" || len(v.Name) > 100 || len(v.Identifier) > 100 || v.ProductID <= 0 {
		failure(w, 400, "valid identifier, name and product required")
		return
	}
	ctx := r.Context()
	tx, e := a.DB.Begin(ctx)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(ctx)
	var previousProduct int64
	e = tx.QueryRow(ctx, "SELECT product_id FROM nozzles WHERE id=$1 FOR UPDATE", id).Scan(&previousProduct)
	if e != nil {
		failure(w, 400, "nozzle not found")
		return
	}
	var occupied bool
	e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM nozzle_sessions WHERE nozzle_id=$1 AND closed_at IS NULL)", id).Scan(&occupied)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	if occupied && (!v.Enabled || previousProduct != v.ProductID) {
		failure(w, 400, "cannot disable or change the product of a nozzle in use")
		return
	}
	var productOK bool
	e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM products WHERE id=$1 AND (enabled OR id=$2))", v.ProductID, previousProduct).Scan(&productOK)
	if e != nil || !productOK {
		failure(w, 400, "select an enabled product")
		return
	}
	_, e = tx.Exec(ctx, "UPDATE nozzles SET identifier=$1,name=$2,product_id=$3,enabled=$4 WHERE id=$5", v.Identifier, v.Name, v.ProductID, v.Enabled, id)
	if e != nil {
		failure(w, 400, "nozzle could not be updated; check the identifier")
		return
	}
	_, e = tx.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id,details) VALUES($1,'update','nozzle',$2,jsonb_build_object('previous_product_id',$3::bigint,'product_id',$4::bigint,'enabled',$5::boolean))", u.ID, id, previousProduct, v.ProductID, v.Enabled)
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
func (a *API) staffUpdate(w http.ResponseWriter, r *http.Request, u auth.User) {
	id, e := pathID(r)
	var v struct {
		Username string `json:"username"`
		Name     string `json:"name"`
		Enabled  bool   `json:"enabled"`
		Password string `json:"password"`
	}
	if e != nil || id <= 0 {
		failure(w, 400, "invalid staff account")
		return
	}
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	v.Username = strings.TrimSpace(v.Username)
	if v.Name == "" || len(v.Name) > 100 || len(v.Username) < 3 || len(v.Username) > 100 {
		failure(w, 400, "valid username and name required")
		return
	}
	var hash string
	if v.Password != "" {
		if e = auth.ValidatePassword(v.Password); e != nil {
			failure(w, 400, e.Error())
			return
		}
		b, e := bcrypt.GenerateFromPassword([]byte(v.Password), bcrypt.DefaultCost)
		if e != nil {
			failure(w, 500, "could not update account")
			return
		}
		hash = string(b)
	}
	ctx := r.Context()
	tx, e := a.DB.Begin(ctx)
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	defer tx.Rollback(ctx)
	var oldEnabled bool
	e = tx.QueryRow(ctx, "SELECT enabled FROM users WHERE id=$1 AND role='staff' FOR UPDATE", id).Scan(&oldEnabled)
	if e != nil {
		failure(w, 400, "staff account not found")
		return
	}
	if !v.Enabled {
		var active bool
		e = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM attendance_sessions WHERE user_id=$1 AND check_out_at IS NULL)", id).Scan(&active)
		if e != nil {
			failure(w, 500, "database request failed")
			return
		}
		if active {
			failure(w, 400, "cannot disable an employee with an active session")
			return
		}
	}
	_, e = tx.Exec(ctx, "UPDATE users SET username=$1,name=$2,enabled=$3,password_hash=CASE WHEN $4='' THEN password_hash ELSE $4 END WHERE id=$5", v.Username, v.Name, v.Enabled, hash, id)
	if e != nil {
		failure(w, 400, "staff account could not be updated; check the username")
		return
	}
	if hash != "" || !v.Enabled {
		if _, e = tx.Exec(ctx, "DELETE FROM sessions WHERE user_id=$1", id); e != nil {
			failure(w, 500, "database request failed")
			return
		}
	}
	_, e = tx.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,entity_type,entity_id,details) VALUES($1,'update','staff',$2,jsonb_build_object('was_enabled',$3::boolean,'enabled',$4::boolean,'password_reset',$5::boolean))", u.ID, id, oldEnabled, v.Enabled, hash != "")
	if e == nil {
		e = tx.Commit(ctx)
	}
	if e != nil {
		failure(w, 500, "database request failed")
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}

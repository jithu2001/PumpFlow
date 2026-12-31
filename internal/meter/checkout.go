package meter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type CheckoutProduct struct {
	ProductID   int64  `json:"product_id"`
	Product     string `json:"product"`
	SalesML     int64  `json:"sales_ml"`
	TestML      int64  `json:"test_ml"`
	PricePaise  *int64 `json:"price_paise_per_litre"`
	AmountPaise *int64 `json:"amount_paise"`
}
type CheckoutResult struct {
	AttendanceID int64             `json:"attendance_id"`
	Products     []CheckoutProduct `json:"products"`
	PreviewToken string            `json:"preview_token,omitempty"`
}

// parsePrice represents currency per litre in paise without floating point.
func parsePrice(s string) (int64, error) {
	if s == "" || strings.TrimSpace(s) != s {
		return 0, invalid("price must be a non-negative amount with up to two decimal places")
	}
	p := strings.Split(s, ".")
	if len(p) > 2 || p[0] == "" || (len(p) == 2 && (len(p[1]) == 0 || len(p[1]) > 2)) {
		return 0, invalid("price must have up to two decimal places")
	}
	for _, part := range p {
		for _, c := range part {
			if c < '0' || c > '9' {
				return 0, invalid("price must be non-negative")
			}
		}
	}
	n, e := strconv.ParseInt(p[0], 10, 64)
	if e != nil || n > (math.MaxInt64-99)/100 {
		return 0, invalid("price is too large")
	}
	var fraction int64
	if len(p) == 2 {
		fraction, _ = strconv.ParseInt(p[1]+strings.Repeat("0", 2-len(p[1])), 10, 64)
	}
	return n*100 + fraction, nil
}
func amountPaise(ml, price int64) (int64, error) {
	amount := new(big.Int).Mul(big.NewInt(ml), big.NewInt(price))
	amount.Add(amount, big.NewInt(500))
	amount.Div(amount, big.NewInt(1000))
	if !amount.IsInt64() {
		return 0, invalid("calculated amount is too large")
	}
	return amount.Int64(), nil
}
func (s Service) PreviewCheckout(ctx context.Context, user int64, in CheckOut) (CheckoutResult, error) {
	return s.checkout(ctx, user, "", in, true)
}
func (s Service) CheckOut(ctx context.Context, user int64, key string, in CheckOut) (CheckoutResult, error) {
	return s.checkout(ctx, user, key, in, false)
}

func (s Service) checkout(ctx context.Context, user int64, key string, in CheckOut, preview bool) (CheckoutResult, error) {
	rs, vals, err := normalized(in.Readings)
	if err != nil {
		return CheckoutResult{}, err
	}
	in.Readings = rs
	tests := map[int64]int64{}
	for _, r := range in.Tests {
		if _, exists := tests[r.NozzleID]; exists || r.NozzleID <= 0 {
			return CheckoutResult{}, invalid("invalid or duplicate test nozzle")
		}
		v, e := ParseLitres(r.Litres)
		if e != nil {
			return CheckoutResult{}, invalidf("invalid test litres for nozzle %d: %w", r.NozzleID, e)
		}
		tests[r.NozzleID] = v
	}
	sort.Slice(in.Tests, func(i, j int) bool { return in.Tests[i].NozzleID < in.Tests[j].NozzleID })
	prices := map[int64]int64{}
	for _, p := range in.Prices {
		if _, exists := prices[p.ProductID]; exists || p.ProductID <= 0 {
			return CheckoutResult{}, invalid("invalid or duplicate product price")
		}
		v, e := parsePrice(p.Price)
		if e != nil {
			return CheckoutResult{}, invalidf("invalid product price: %w", e)
		}
		prices[p.ProductID] = v
	}
	sort.Slice(in.Prices, func(i, j int) bool { return in.Prices[i].ProductID < in.Prices[j].ProductID })
	var tx pgx.Tx
	var hash []byte
	if preview {
		tx, err = s.DB.Begin(ctx)
		if err != nil {
			return CheckoutResult{}, err
		}
		var enabled bool
		err = tx.QueryRow(ctx, "SELECT enabled FROM users WHERE id=$1 FOR NO KEY UPDATE", user).Scan(&enabled)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !enabled) {
			tx.Rollback(ctx)
			return CheckoutResult{}, invalid("account unavailable")
		}
		if err != nil {
			tx.Rollback(ctx)
			return CheckoutResult{}, err
		}
	} else {
		var old []byte
		tx, old, hash, err = begin(ctx, s.DB, user, key, "check-out", in)
		if err != nil {
			return CheckoutResult{}, err
		}
		if old != nil {
			var saved CheckoutResult
			if json.Unmarshal(old, &saved) != nil {
				return CheckoutResult{}, errors.New("invalid saved response")
			}
			return saved, nil
		}
	}
	defer tx.Rollback(ctx)
	var out CheckoutResult
	err = tx.QueryRow(ctx, "SELECT id FROM attendance_sessions WHERE user_id=$1 AND check_out_at IS NULL FOR UPDATE", user).Scan(&out.AttendanceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, invalid("no active attendance session")
	}
	if err != nil {
		return out, err
	}
	locked, err := tx.Query(ctx, "SELECT n.id FROM nozzles n JOIN nozzle_sessions ns ON ns.nozzle_id=n.id WHERE ns.attendance_id=$1 AND ns.closed_at IS NULL ORDER BY n.id FOR UPDATE OF n", out.AttendanceID)
	if err != nil {
		return out, err
	}
	for locked.Next() {
		var id int64
		if err = locked.Scan(&id); err != nil {
			locked.Close()
			return out, err
		}
	}
	err = locked.Err()
	locked.Close()
	if err != nil {
		return out, err
	}
	rows, err := tx.Query(ctx, `SELECT ns.nozzle_id,ns.effective_opening_ml,n.identifier,ns.product_id,p.name FROM nozzle_sessions ns JOIN nozzles n ON n.id=ns.nozzle_id JOIN products p ON p.id=ns.product_id WHERE ns.attendance_id=$1 AND ns.closed_at IS NULL ORDER BY ns.nozzle_id FOR UPDATE OF n,ns`, out.AttendanceID)
	if err != nil {
		return out, err
	}
	type item struct {
		ID        int64
		Opening   int64
		Name      string
		ProductID int64
		Product   string
	}
	var items []item
	for rows.Next() {
		var x item
		if err = rows.Scan(&x.ID, &x.Opening, &x.Name, &x.ProductID, &x.Product); err != nil {
			rows.Close()
			return out, err
		}
		items = append(items, x)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return out, err
	}
	if len(items) != len(rs) {
		return out, invalid("a closing reading is required for every assigned nozzle")
	}
	groups := map[int64]*CheckoutProduct{}
	seen := map[int64]bool{}
	for _, x := range items {
		v, ok := vals[x.ID]
		if !ok {
			return out, invalidf("closing reading missing for nozzle %s", x.Name)
		}
		if v < x.Opening {
			return out, invalidf("nozzle %s: closing reading cannot be less than opening reading", x.Name)
		}
		test := tests[x.ID]
		if test > v-x.Opening {
			return out, invalidf("nozzle %s: test litres cannot exceed dispensed litres", x.Name)
		}
		seen[x.ID] = true
		g := groups[x.ProductID]
		if g == nil {
			g = &CheckoutProduct{ProductID: x.ProductID, Product: x.Product}
			groups[x.ProductID] = g
		}
		sales := v - x.Opening - test
		if sales > math.MaxInt64-g.SalesML || test > math.MaxInt64-g.TestML {
			return out, invalid("total litres are too large")
		}
		g.SalesML += sales
		g.TestML += test
	}
	for id := range tests {
		if !seen[id] {
			return out, invalid("test litres supplied for an unassigned nozzle")
		}
	}
	for id := range prices {
		if groups[id] == nil {
			return out, invalid("price supplied for an unassigned product")
		}
	}
	out.Products = make([]CheckoutProduct, 0, len(groups))
	for id, g := range groups {
		if p, ok := prices[id]; ok {
			g.PricePaise = &p
			amount, e := amountPaise(g.SalesML, p)
			if e != nil {
				return out, e
			}
			g.AmountPaise = &amount
		}
		out.Products = append(out.Products, *g)
	}
	sort.Slice(out.Products, func(i, j int) bool { return out.Products[i].ProductID < out.Products[j].ProductID })
	tokenInput := struct {
		AttendanceID int64
		Products     []CheckoutProduct
		Readings     []Reading
		Tests        []Reading
		Prices       []ProductPrice
	}{out.AttendanceID, out.Products, in.Readings, in.Tests, in.Prices}
	raw, _ := json.Marshal(tokenInput)
	sum := sha256.Sum256(raw)
	out.PreviewToken = hex.EncodeToString(sum[:])
	if preview {
		return out, nil
	}
	if in.PreviewToken != "" && in.PreviewToken != out.PreviewToken {
		return CheckoutResult{}, invalid("checkout details changed; review them again")
	}
	var checkedOutAt time.Time
	if err = tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&checkedOutAt); err != nil {
		return out, err
	}
	for _, x := range items {
		var price *int64
		if p, ok := prices[x.ProductID]; ok {
			price = &p
		}
		_, err = tx.Exec(ctx, "UPDATE nozzle_sessions SET submitted_closing_ml=$1,effective_closing_ml=$1,closed_at=$4,test_ml=$5,price_paise_per_litre=$6 WHERE attendance_id=$2 AND nozzle_id=$3", vals[x.ID], out.AttendanceID, x.ID, checkedOutAt, tests[x.ID], price)
		if err != nil {
			return out, err
		}
		if _, err = tx.Exec(ctx, "UPDATE nozzles SET current_ml=$1 WHERE id=$2", vals[x.ID], x.ID); err != nil {
			return out, err
		}
	}
	_, err = tx.Exec(ctx, "UPDATE attendance_sessions SET check_out_at=$2, requires_review=((check_in_at AT TIME ZONE 'Asia/Kolkata')::date < ($2::timestamptz AT TIME ZONE 'Asia/Kolkata')::date) WHERE id=$1", out.AttendanceID, checkedOutAt)
	if err != nil {
		return out, err
	}
	if err = finish(ctx, tx, user, key, "check-out", hash, out); err != nil {
		return out, err
	}
	return out, nil
}

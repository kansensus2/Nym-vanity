package main

// Платные уровни: шаблоны от 5 символов оплачиваются переводом NYM на адрес
// разработчика с кодом заказа в поле memo. Программа сама находит перевод
// в блокчейне Nyx через публичный REST API — без своего сервера.

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const payAddress = "n1w66ywc7t8meudzen6ynejhmd8cxcf8eqc6t4q2"
const payDenom = "unym" // 1 NYM = 1 000 000 unym

var payEndpoints = []string{"https://api.nymtech.net", "https://rest.cosmos.directory/nyx"}

const freeChars = 4 // до стольких символов в КАЖДОЙ строке — бесплатно

// maxFieldLen: длина самой длинной строки шаблона (начало, окончание, «содержит»).
func maxFieldLen(j *Job) int {
	return max(len(j.Prefix), len(j.Suffix), len(j.Contains))
}

// patternChars оставлено для совместимости: теперь это длина самой длинной строки.
func patternChars(j *Job) int { return maxFieldLen(j) }

// regexChars: поиск по regex оплачивается как строка из 7 символов.
const regexChars = 7

// Цены: 5-й символ — 50 NYM, каждый следующий — ×r, где r подобран так, чтобы
// совпадение всех 38 символов адреса после «n1» стоило ровно весь запас NYM
// (1 000 000 000). r = (1e9 / 50)^(1/33) ≈ 1.6643.
const (
	nymSupply   = 1_000_000_000
	addrChars   = 38 // символов после «n1»: 32 данных + 6 контрольной суммы
	basePrice   = 50
	firstPaidCh = 5
)

var priceTable = func() []int64 { // индекс — длина строки 0..38
	t := make([]int64, addrChars+1)
	r := math.Pow(float64(nymSupply)/basePrice, 1.0/float64(addrChars-firstPaidCh))
	for l := firstPaidCh; l <= addrChars; l++ {
		t[l] = int64(math.Round(basePrice * math.Pow(r, float64(l-firstPaidCh))))
	}
	t[addrChars] = nymSupply
	return t
}()

// priceFirstNYM: цена первого адреса в NYM по длине самой длинной строки. 0 — бесплатно.
func priceFirstNYM(chars int, regex bool) *big.Int {
	if regex && chars < regexChars {
		chars = regexChars
	}
	if chars <= freeChars {
		return big.NewInt(0)
	}
	if chars > addrChars {
		chars = addrChars
	}
	return big.NewInt(priceTable[chars])
}

// priceTotalNYM: каждый следующий адрес удваивает сумму (первый × 2^(n−1)),
// но не больше всего запаса NYM.
func priceTotalNYM(chars int, regex bool, count int) *big.Int {
	p := priceFirstNYM(chars, regex)
	if count < 1 {
		count = 1
	}
	p.Mul(p, new(big.Int).Lsh(big.NewInt(1), uint(count-1)))
	if lim := big.NewInt(nymSupply); p.Cmp(lim) > 0 {
		p = lim
	}
	return p
}

// tierPriceNYM — цена первого адреса (int64; для очень длинных строк — максимум int64).
func tierPriceNYM(chars int, regex bool) int64 {
	p := priceFirstNYM(chars, regex)
	if !p.IsInt64() {
		return 1<<63 - 1
	}
	return p.Int64()
}

func fmtNYM(v *big.Int) string { return v.String() }

// ───────────────────────── заказы ─────────────────────────

type Order struct {
	Code      string `json:"code"`
	Prefix    string `json:"prefix"`
	Suffix    string `json:"suffix"`
	Contains  string `json:"contains"`
	Regex     string `json:"regex,omitempty"`
	Chars     int    `json:"chars"`
	Count     int    `json:"count"`
	Price     string `json:"price"`              // NYM за всё, десятичная строка (может быть огромной)
	PriceNYM  int64  `json:"priceNym,omitempty"` // старый формат (до 2.6)
	Created   int64  `json:"created"`
	PaidTx    string `json:"paidTx,omitempty"`
	Delivered int    `json:"delivered"`
}

func (o *Order) Paid() bool { return o.PaidTx != "" }

// Total — сумма заказа в NYM.
func (o *Order) Total() *big.Int {
	if v, ok := new(big.Int).SetString(o.Price, 10); ok {
		return v
	}
	return big.NewInt(o.PriceNYM)
}

func (o *Order) Remaining() int  { return o.Count - o.Delivered }
func (o *Order) Fulfilled() bool { return o.Paid() && o.Delivered >= o.Count }

func (o *Order) matches(j *Job) bool {
	return o.Prefix == j.Prefix && o.Suffix == j.Suffix && o.Contains == j.Contains && o.Regex == j.Regex
}

type orderStore struct {
	mu     sync.Mutex
	path   string
	Orders []*Order `json:"orders"`
}

func newOrderStore(path string) *orderStore {
	s := &orderStore{path: path}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, s)
	}
	changed := false
	for _, o := range s.Orders { // старые коды NV-XXXX-XXXX → NVXXXXXXXX
		if n := normCode(o.Code); n != o.Code {
			o.Code, changed = n, true
		}
	}
	if changed {
		s.saveLocked()
	}
	return s
}

func (s *orderStore) saveLocked() {
	b, _ := json.MarshalIndent(s, "", "  ")
	os.MkdirAll(filepath.Dir(s.path), 0o700)
	os.WriteFile(s.path, b, 0o600)
}

func randCode() string {
	const alpha = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ" // без похожих 0/O, 1/I
	b := make([]byte, 8)
	for i := range b {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(alpha))))
		b[i] = alpha[n.Int64()]
	}
	// только буквы и цифры: Nym Wallet не принимает в memo другие знаки
	return "NV" + string(b)
}

// normCode: буквы и цифры в верхнем регистре — сравниваем memo и код без учёта
// пробелов, дефисов и регистра.
func normCode(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// activeFor: оплаченный и не исчерпанный заказ для этого шаблона.
func (s *orderStore) activeFor(j *Job) *Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.Orders {
		if o.matches(j) && o.Paid() && !o.Fulfilled() {
			return o
		}
	}
	return nil
}

// quote: существующий неоплаченный заказ на этот шаблон и количество или новый.
func (s *orderStore) quote(j *Job) *Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	chars := maxFieldLen(j)
	total := priceTotalNYM(chars, j.Regex != "", j.Count)
	for _, o := range s.Orders {
		if o.matches(j) && !o.Paid() && o.Count == j.Count && o.Total().Cmp(total) == 0 {
			return o
		}
	}
	o := &Order{Code: randCode(), Prefix: j.Prefix, Suffix: j.Suffix, Contains: j.Contains, Regex: j.Regex,
		Chars: chars, Count: j.Count, Price: total.String(), Created: time.Now().Unix()}
	s.Orders = append(s.Orders, o)
	s.saveLocked()
	return o
}

func (s *orderStore) get(code string) *Order {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.Orders {
		if o.Code == normCode(code) {
			return o
		}
	}
	return nil
}

func (s *orderStore) markPaid(code, tx string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.Orders {
		if o.Code == code {
			o.PaidTx = tx
		}
	}
	s.saveLocked()
}

func (s *orderStore) delivered(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range s.Orders {
		if o.Code == code {
			o.Delivered++
		}
	}
	s.saveLocked()
}

// ───────────────────────── проверка оплаты в блокчейне ─────────────────────────

type chainTx struct {
	Hash      string
	Code      int
	Time      time.Time
	Memo      string
	ToUnym    *big.Int // сумма unym, пришедшая на payAddress в MsgSend
	From      string
	RawAmount string
}

type txSearchResp struct {
	Txs []struct {
		Body struct {
			Memo     string            `json:"memo"`
			Messages []json.RawMessage `json:"messages"`
		} `json:"body"`
	} `json:"txs"`
	TxResponses []struct {
		TxHash    string `json:"txhash"`
		Code      int    `json:"code"`
		Timestamp string `json:"timestamp"`
	} `json:"tx_responses"`
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type msgSend struct {
	Type   string `json:"@type"`
	From   string `json:"from_address"`
	To     string `json:"to_address"`
	Amount []struct {
		Denom  string `json:"denom"`
		Amount string `json:"amount"`
	} `json:"amount"`
}

var payHTTP = &http.Client{Timeout: 25 * time.Second}

func parseTxSearch(b []byte, to string) ([]chainTx, error) {
	var r txSearchResp
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	if r.Message != "" && len(r.TxResponses) == 0 {
		return nil, errors.New(r.Message)
	}
	var out []chainTx
	for i, tr := range r.TxResponses {
		t := chainTx{Hash: tr.TxHash, Code: tr.Code, ToUnym: new(big.Int)}
		t.Time, _ = time.Parse(time.RFC3339, tr.Timestamp)
		if i < len(r.Txs) {
			t.Memo = strings.TrimSpace(r.Txs[i].Body.Memo)
			for _, raw := range r.Txs[i].Body.Messages {
				var m msgSend
				if json.Unmarshal(raw, &m) != nil || m.Type != "/cosmos.bank.v1beta1.MsgSend" || m.To != to {
					continue
				}
				t.From = m.From
				for _, a := range m.Amount {
					if a.Denom == payDenom {
						if v, ok := new(big.Int).SetString(a.Amount, 10); ok {
							t.ToUnym.Add(t.ToUnym, v)
						}
					}
				}
			}
		}
		out = append(out, t)
	}
	return out, nil
}

var payLastSource string

// recentPayments: последние переводы на адрес оплаты (новые сначала).
func recentPayments(limit int) ([]chainTx, error) { return recentTransfersTo(payAddress, limit) }

func recentTransfersTo(addr string, limit int) ([]chainTx, error) {
	var lastErr error
	for _, base := range payEndpoints {
		// Cosmos SDK ≥ 0.50 — параметр query, раньше — events
		for _, style := range []string{"query", "events"} {
			q := url.Values{}
			q.Set(style, fmt.Sprintf("transfer.recipient='%s'", addr))
			q.Set("order_by", "ORDER_BY_DESC")
			q.Set("pagination.limit", fmt.Sprint(limit))
			q.Set("limit", fmt.Sprint(limit))
			q.Set("page", "1")
			u := base + "/cosmos/tx/v1beta1/txs?" + q.Encode()
			resp, err := payHTTP.Get(u)
			if err != nil {
				lastErr = err
				break // сеть/хост недоступен — пробуем следующий адрес
			}
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			resp.Body.Close()
			if resp.StatusCode != 200 {
				lastErr = fmt.Errorf("%s: HTTP %d %s", base, resp.StatusCode, strings.TrimSpace(string(b[:min(len(b), 200)])))
				continue
			}
			txs, err := parseTxSearch(b, addr)
			if err != nil {
				lastErr = err
				continue
			}
			payLastSource = base + " (" + style + ")"
			return txs, nil
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no endpoint answered")
	}
	return nil, lastErr
}

// findPayment ищет успешный перевод с кодом заказа в memo и суммой не меньше цены.
var paymentsFunc = recentPayments

func findPayment(o *Order) (string, error) {
	txs, err := paymentsFunc(100)
	if err != nil {
		return "", err
	}
	need := new(big.Int).Mul(o.Total(), big.NewInt(1_000_000))
	created := time.Unix(o.Created, 0).Add(-15 * time.Minute)
	for _, t := range txs {
		if t.Code != 0 || !strings.Contains(normCode(t.Memo), normCode(o.Code)) {
			continue
		}
		if !t.Time.IsZero() && t.Time.Before(created) {
			continue
		}
		if t.ToUnym.Cmp(need) >= 0 {
			return t.Hash, nil
		}
		return "", fmt.Errorf("underpaid: %s unym < %s unym (tx %s)", t.ToUnym, need, t.Hash)
	}
	return "", nil
}

// runPayTest — диагностика API (nym-vanity-cli.exe --paytest [адрес]).
func runPayTest() {
	addr := payAddress
	if len(os.Args) > 2 {
		addr = os.Args[2]
	}
	if resp, err := payHTTP.Get(payEndpoints[0] + "/cosmos/bank/v1beta1/balances/" + addr); err == nil {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		fmt.Printf("balance %s: HTTP %d %s\n", addr, resp.StatusCode, strings.TrimSpace(string(b)))
	} else {
		fmt.Println("balance error:", err)
	}
	if resp, err := payHTTP.Get(payEndpoints[0] + "/cosmos/base/tendermint/v1beta1/node_info"); err == nil {
		var ni struct {
			AppVersion struct {
				CosmosSDK string `json:"cosmos_sdk_version"`
				Version   string `json:"version"`
				Name      string `json:"name"`
			} `json:"application_version"`
		}
		json.NewDecoder(resp.Body).Decode(&ni)
		resp.Body.Close()
		fmt.Printf("node: %s %s, cosmos-sdk %s\n", ni.AppVersion.Name, ni.AppVersion.Version, ni.AppVersion.CosmosSDK)
	}
	txs, err := recentTransfersTo(addr, 5)
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Printf("ok via %s: %d recent transfer(s) to %s\n", payLastSource, len(txs), addr)
	for _, t := range txs {
		fmt.Printf("  %s code=%d time=%s memo=%q amount=%s unym from=%s\n", t.Hash, t.Code, t.Time.Format(time.RFC3339), t.Memo, t.ToUnym, t.From)
	}
}

// payRequired — поиск платный, нужен оплаченный заказ.
type payRequired struct{ Order *Order }

func (p *payRequired) Error() string {
	return fmt.Sprintf("payment required: %s NYM to %s with memo %s", p.Order.Total(), payAddress, p.Order.Code)
}

// CheckPayment проверяет в блокчейне оплату заказа.
func (e *Engine) CheckPayment(code string) (*Order, error) {
	o := e.orders.get(code)
	if o == nil {
		return nil, errors.New("unknown order")
	}
	if o.Paid() {
		return o, nil
	}
	tx, err := findPayment(o)
	if err != nil {
		return o, err
	}
	if tx != "" {
		logf("payment found for %s: %s", code, tx)
		e.orders.markPaid(code, tx)
	}
	return e.orders.get(code), nil
}

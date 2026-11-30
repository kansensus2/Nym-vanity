//go:build !windows

package main

import (
	"math/big"
	"path/filepath"
	"testing"
	"time"
)

const txFixture = `{
 "txs":[
  {"body":{"messages":[{"@type":"/cosmos.bank.v1beta1.MsgSend","from_address":"n1buyer","to_address":"` + payAddress + `","amount":[{"denom":"unym","amount":"150000000"}]}],"memo":" NV-ABCD-EFGH "}},
  {"body":{"messages":[{"@type":"/cosmos.bank.v1beta1.MsgSend","from_address":"n1cheap","to_address":"` + payAddress + `","amount":[{"denom":"unym","amount":"1000000"}]}],"memo":"NV-LOW0-PAID"}},
  {"body":{"messages":[{"@type":"/cosmwasm.wasm.v1.MsgExecuteContract","sender":"n1x"}],"memo":"other"}}
 ],
 "tx_responses":[
  {"txhash":"AAA","code":0,"timestamp":"2099-01-01T00:00:00Z"},
  {"txhash":"BBB","code":0,"timestamp":"2099-01-01T00:00:00Z"},
  {"txhash":"CCC","code":0,"timestamp":"2099-01-01T00:00:00Z"}
 ],
 "pagination":null,"total":"3"}`

func TestParseTxSearch(t *testing.T) {
	txs, err := parseTxSearch([]byte(txFixture), payAddress)
	if err != nil || len(txs) != 3 {
		t.Fatal(err, len(txs))
	}
	if txs[0].ToUnym.Cmp(big.NewInt(150000000)) != 0 || txs[0].Memo != "NV-ABCD-EFGH" || txs[0].From != "n1buyer" {
		t.Fatalf("%+v", txs[0])
	}
	if txs[2].ToUnym.Sign() != 0 {
		t.Fatal("wasm msg counted")
	}
}

func TestFindPayment(t *testing.T) {
	old := paymentsFunc
	defer func() { paymentsFunc = old }()
	paymentsFunc = func(int) ([]chainTx, error) { return parseTxSearch([]byte(txFixture), payAddress) }
	now := time.Now().Unix()
	// достаточно: 150 NYM за 150 NYM
	if tx, err := findPayment(&Order{Code: "NV-ABCD-EFGH", PriceNYM: 150, Created: now}); err != nil || tx != "AAA" {
		t.Fatal(tx, err)
	}
	// недоплата
	if _, err := findPayment(&Order{Code: "NV-LOW0-PAID", PriceNYM: 50, Created: now}); err == nil {
		t.Fatal("underpaid accepted")
	}
	// memo без дефисов, в нижнем регистре и с пробелами — тоже засчитывается
	if tx, err := findPayment(&Order{Code: "NVABCDEFGH", PriceNYM: 150, Created: now}); err != nil || tx != "AAA" {
		t.Fatal("normalized", tx, err)
	}
	// новый код — только буквы и цифры
	for i := 0; i < 50; i++ {
		c := randCode()
		if normCode(c) != c || len(c) != 10 {
			t.Fatal("bad code", c)
		}
	}
	// перевода с таким кодом нет
	if tx, err := findPayment(&Order{Code: "NV-NONE-XXXX", PriceNYM: 50, Created: now}); err != nil || tx != "" {
		t.Fatal(tx, err)
	}
	// перевод старше заказа не засчитывается
	paymentsFunc = func(int) ([]chainTx, error) {
		return []chainTx{{Hash: "OLD", Memo: "NV-ABCD-EFGH", ToUnym: big.NewInt(1e12), Time: time.Now().Add(-48 * time.Hour)}}, nil
	}
	if tx, _ := findPayment(&Order{Code: "NV-ABCD-EFGH", PriceNYM: 1, Created: now}); tx != "" {
		t.Fatal("old tx accepted")
	}
}

func TestTiers(t *testing.T) {
	first := map[int]string{1: "0", 4: "0", 5: "50", 6: "83", 7: "139", 8: "231", 9: "384", 10: "639", 20: "104141", 32: "47047874", 38: "1000000000", 50: "1000000000"}
	for c, want := range first {
		if got := priceFirstNYM(c, false).String(); got != want {
			t.Fatalf("%d chars: %s want %s", c, got, want)
		}
	}
	// цены растут с каждым символом и не превышают запас NYM
	for l := 6; l <= addrChars; l++ {
		if priceTable[l] <= priceTable[l-1] || priceTable[l] > nymSupply {
			t.Fatalf("table at %d: %d", l, priceTable[l])
		}
	}
	total := map[int]string{1: "50", 2: "100", 3: "200", 4: "400", 5: "800"}
	for n, want := range total {
		if got := priceTotalNYM(5, false, n).String(); got != want {
			t.Fatalf("5 chars × %d: %s want %s", n, got, want)
		}
	}
	// потолок — весь запас NYM
	if v := priceTotalNYM(30, false, 7).String(); v != "1000000000" {
		t.Fatal("cap", v)
	}
	if v := priceTotalNYM(32, false, 1000).String(); v != "1000000000" {
		t.Fatal("cap big", v)
	}
	if priceFirstNYM(1, true).String() != "139" {
		t.Fatal("regex must cost as 7 chars")
	}
	if maxFieldLen(&Job{Prefix: "abcd", Suffix: "wxyz", Contains: "qqqq"}) != 4 {
		t.Fatal("max field")
	}
}

func TestEnginePaywall(t *testing.T) {
	e, _ := newTestEngine(t)
	e.orders = newOrderStore(filepath.Join(t.TempDir(), "orders.json"))
	// по 4 символа в трёх строках (12 всего) — бесплатно
	if err := e.Start(Job{Mode: "key", Prefix: "qqqq", Suffix: "zzzz", Contains: "pppp", Count: 1, Device: "cpu", CPUThreads: 1}); err != nil {
		t.Fatalf("4+4+4 must be free: %v", err)
	}
	e.Stop()
	e.Wait()
	// 5 символов в одной строке, 2 адреса — 50 + удвоение = 100 NYM
	j := Job{Mode: "key", Prefix: "qqqqq", Count: 2, Device: "cpu", CPUThreads: 2}
	pr, ok := e.Start(j).(*payRequired)
	if !ok || pr.Order.Total().String() != "100" || pr.Order.Chars != 5 {
		t.Fatalf("want payRequired 100 NYM, got %v", pr)
	}
	// 3 адреса — 200 NYM, отдельный заказ
	j3 := j
	j3.Count = 3
	if pr3 := e.Start(j3).(*payRequired); pr3.Order.Total().String() != "200" || pr3.Order.Code == pr.Order.Code {
		t.Fatalf("3 addresses: %s", pr3.Order.Total())
	}
	// тот же запрос — тот же код
	if e.Start(j).(*payRequired).Order.Code != pr.Order.Code {
		t.Fatal("new code for same unpaid order")
	}
	// оплачено, один адрес уже выдан — новый поиск ровно на оставшийся 1 адрес
	e.orders.markPaid(pr.Order.Code, "TX")
	e.orders.delivered(pr.Order.Code)
	j.Count = 50
	if err := e.Start(j); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	gotCount, gotCode := e.job.Count, e.job.OrderCode
	e.mu.Unlock()
	if gotCount != 1 || gotCode != pr.Order.Code {
		t.Fatalf("job count %d code %s", gotCount, gotCode)
	}
	st := waitDone(t, e, 300*time.Second)
	if len(st.Found) != 1 {
		t.Fatalf("found %d, want 1", len(st.Found))
	}
	// заказ исполнен — нужна новая оплата
	j.Count = 2
	if _, ok := e.Start(j).(*payRequired); !ok {
		t.Fatal("fulfilled order reused")
	}
	if _, ok := e.Start(Job{Mode: "key", Regex: "^q", Count: 1, Device: "cpu", CPUThreads: 1}).(*payRequired); !ok {
		t.Fatal("regex free")
	}
}

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const fixture = `<table><tr><th>官方储备资产</th><th colspan="2">2026.01</th></tr><tr><td>项目</td><td>亿美元</td><td>亿SDR</td></tr><tr><td>外汇储备</td><td>33,990.78</td><td>24597.67</td></tr><tr><td>黄金 Gold</td><td>3695.82</td><td>2674.51</td></tr><tr><td></td><td>7419万盎司</td><td>7419万盎司</td></tr></table>`

func extraction() []extracted {
	return []extracted{
		{Table: 0, Row: 2, Col: 1, PeriodRow: 0, PeriodCol: 1, UnitRow: 1, UnitCol: 1, Period: "2026-01", Raw: "33,990.78", Unit: "亿美元", Kind: "forex"},
		{Table: 0, Row: 3, Col: 1, PeriodRow: 0, PeriodCol: 1, UnitRow: 1, UnitCol: 1, Period: "2026-01", Raw: "3695.82", Unit: "亿美元", Kind: "gold"},
		{Table: 0, Row: 4, Col: 1, PeriodRow: 0, PeriodCol: 1, UnitRow: 4, UnitCol: 1, Period: "2026-01", Raw: "7419", Unit: "万盎司", Kind: "gold"},
	}
}
func TestEvidence(t *testing.T) {
	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(fixture))
	ts := tables(doc)
	rows, e := validateExtract(ts, extraction(), "https://example.com/source")
	if e != nil {
		t.Fatal(e)
	}
	if len(rows) != 3 || rows[0].Values[0] != 3399078000000 || rows[2].Values[0] != 74190000 || rows[0].Timestamps[0] != time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("bad conversion: %+v", rows)
	}
	if _, err := validateExtract(ts, extraction()[:1], "https://example.com"); err == nil {
		t.Fatal("accepted missing published samples")
	}
	for _, change := range []func(*extracted){func(x *extracted) { x.Period = "2026-02" }, func(x *extracted) { x.Raw = "999" }, func(x *extracted) { x.Unit = "美元" }, func(x *extracted) { x.Col = 2; x.Raw = "24597.67"; x.UnitCol = 2 }, func(x *extracted) { x.Kind = "gold" }} {
		data := extraction()
		change(&data[0])
		if _, e = validateExtract(ts, data, "https://example.com"); e == nil {
			t.Fatal("accepted invented/misaligned evidence")
		}
	}
}
func TestLifecycle(t *testing.T) {
	dir := t.TempDir()
	var llm, source, collector, heartbeat atomic.Int32
	var revision atomic.Bool
	var fail atomic.Bool
	fail.Store(true)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/safe/whcb/index.html":
			source.Add(1)
			fmt.Fprint(w, `<a href="/safe/whcb/index_2.html">下一页</a>`)
		case "/safe/whcb/index_2.html":
			source.Add(1)
			fmt.Fprint(w, `<a href="/safe/2026/01/1.html">官方储备资产（2026年）</a>`)
		case "/safe/2026/01/1.html":
			source.Add(1)
			fmt.Fprint(w, `<a href="/safe/2026/01/2.html">html</a>`)
		case "/safe/2026/01/2.html":
			source.Add(1)
			etag := "v1"
			body := fixture
			if revision.Load() {
				etag = "v2"
				body = strings.ReplaceAll(body, "33,990.78", "33,991.78")
			}
			if r.Header.Get("If-None-Match") == etag {
				w.WriteHeader(304)
				return
			}
			w.Header().Set("ETag", etag)
			fmt.Fprint(w, body)
		case "/v1/chat/completions":
			llm.Add(1)
			if r.Header.Get("Authorization") != "Bearer model-token" {
				t.Error("wrong model auth")
			}
			data := extraction()
			if revision.Load() {
				data[0].Raw = "33,991.78"
			}
			b, _ := json.Marshal(map[string]any{"data": data})
			json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": string(b)}}}})
		case "/api/v1/claws/test-cid/heartbeat":
			heartbeat.Add(1)
			if r.Header.Get("Authorization") != "Bearer claw-token" {
				t.Error("wrong heartbeat auth")
			}
			fmt.Fprint(w, `{"ok":true}`)
		case "/api/v1/claws/test-cid/collector":
			collector.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil || strings.Contains(string(body), `"source_url"`) || strings.Contains(string(body), `"dates"`) {
				t.Errorf("invalid collector body: %s (%v)", body, err)
			}
			if r.Header.Get("Authorization") != "Bearer claw-token" || r.Header.Get("Content-Type") != "application/json" {
				t.Error("wrong collector headers")
			}
			if fail.Load() {
				w.WriteHeader(502)
				fmt.Fprint(w, `{"error":"temporary"}`)
				return
			}
			w.WriteHeader(201)
			fmt.Fprint(w, `{"ok":true}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := config{Source: srv.URL + "/safe/whcb/index.html", Cache: filepath.Join(dir, "cache"), Output: filepath.Join(dir, "reserves.jsonl"), Base: srv.URL, CID: "test-cid", Token: "claw-token", LLMBase: srv.URL + "/v1", Model: "fake", LLMToken: "model-token", Dry: true, Refresh: 24 * time.Hour}
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if collector.Load() != 0 || llm.Load() != 1 || source.Load() != 4 || heartbeat.Load() == 0 {
		t.Fatal("dry-run/discovery failed")
	}
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if source.Load() != 4 || llm.Load() != 1 {
		t.Fatal("TTL cache not reused")
	}
	c.Refresh = 0
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if llm.Load() != 1 {
		t.Fatal("304 re-extracted")
	}
	c.Dry = false
	c.Push = true
	if e := run(c); e == nil {
		t.Fatal("expected failed collector")
	}
	fail.Store(false)
	before := source.Load()
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if source.Load() != before || llm.Load() != 1 {
		t.Fatal("push fetched source/model")
	}
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if collector.Load() != 2 {
		t.Fatal("acknowledged rows replayed")
	}
	rows, e := readRows(c.Output)
	if e != nil {
		t.Fatal(e)
	}
	rows[0].Values[0]++
	var b strings.Builder
	for _, s := range rows {
		line, _ := encodeCache(s)
		b.Write(line)
	}
	os.WriteFile(c.Output, []byte(b.String()), 0600)
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if collector.Load() != 3 {
		t.Fatal("manual edit was not pushed")
	}
	a := app{cfg: c}
	if e = a.load(); e != nil {
		t.Fatal(e)
	}
	foundRetry := false
	for _, r := range a.state.Receipts {
		if r.Attempts == 2 && r.Done {
			foundRetry = true
		}
	}
	if !foundRetry {
		t.Fatal("retry state lost")
	}

	// Reverting a manual correction must resend the earlier value, not reuse its old receipt.
	rows[0].Values[0]--
	b.Reset()
	for _, s := range rows {
		line, _ := encodeCache(s)
		b.Write(line)
	}
	os.WriteFile(c.Output, []byte(b.String()), 0600)
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if collector.Load() != 4 {
		t.Fatal("reverted correction skipped")
	}
	revision.Store(true)
	c.Push = false
	c.Dry = true
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	updated, e := readRows(c.Output)
	if e != nil || len(updated) != 3 || updated[0].Values[0] != 3399178000000 {
		t.Fatalf("source revision not applied: %v %+v", e, updated)
	}
	if llm.Load() != 2 {
		t.Fatal("updated source not re-extracted")
	}
	c.Push = true
	c.Dry = false
	if e := run(c); e != nil {
		t.Fatal(e)
	}
	if collector.Load() != 5 {
		t.Fatal("source revision not pushed")
	}
	c.Dry = true
	if e := run(c); e == nil {
		t.Fatal("accepted dry-run + push")
	}
	f, e := lockFile(filepath.Join(c.Cache, "run.lock"))
	if e != nil {
		t.Fatal(e)
	}
	defer unlock(f)
	c.Dry = false
	if e = run(c); e == nil {
		t.Fatal("concurrent cache access accepted")
	}
}
func TestBatchBoundaries(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.ContentLength > maxBatch || r.ContentLength == 0 {
			t.Error("invalid batch size")
		}
		if calls == 2 {
			w.WriteHeader(502)
			fmt.Fprint(w, `{"error":"retry"}`)
			return
		}
		w.WriteHeader(201)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()
	a := app{cfg: config{Cache: dir, Output: filepath.Join(dir, "out.jsonl"), Base: srv.URL, CID: "cid", Token: "t"}, client: srv.Client()}
	a.load()
	var rows []sample
	for i := 0; i < 600; i++ {
		rows = append(rows, sample{map[string]string{"__name__": "test", "source_url": "https://example.com/", "description": strings.Repeat("中", 1300), "id": fmt.Sprint(i)}, []float64{1}, []int64{1}})
	}
	if e := a.appendRows(rows); e != nil {
		t.Fatal(e)
	}
	if e := a.push(); e == nil {
		t.Fatal("expected second batch failure")
	}
	done, pending := 0, 0
	for _, r := range a.state.Receipts {
		if r.Done {
			done++
		} else {
			pending++
		}
	}
	if done == 0 || pending == 0 {
		t.Fatal("batch acknowledgement not isolated")
	}
	if e := a.push(); e != nil {
		t.Fatal(e)
	}
	if calls != 3 {
		t.Fatal("replayed confirmed batch")
	}
}

func TestOfficialTable(t *testing.T) {
	b, e := os.ReadFile("testdata/safe_2026.html")
	if e != nil {
		t.Fatal(e)
	}
	doc, e := goquery.NewDocumentFromReader(strings.NewReader(string(b)))
	if e != nil {
		t.Fatal(e)
	}
	ts := tables(doc)
	var data []extracted
	for month := 1; month <= 11; month++ {
		col := 2*month - 1
		for _, row := range []int{5, 8, 9} {
			kind, unit, unitRow := "forex", "亿美元", 3
			if row > 5 {
				kind = "gold"
			}
			if row == 9 {
				unit = "万盎司"
				unitRow = 9
			}
			data = append(data, extracted{Table: 0, Row: row, Col: col, PeriodRow: 2, PeriodCol: col, UnitRow: unitRow, UnitCol: col, Period: fmt.Sprintf("2026-%02d", month), Raw: strings.TrimSuffix(ts[0].Cells[row][col], unit), Unit: unit, Kind: kind})
		}
	}
	rows, e := validateExtract(ts, data, "http://m.safe.gov.cn/safe/2026/0206/27116.html")
	if e != nil {
		t.Fatal(e)
	}
	if len(rows) != 33 {
		t.Fatalf("expected 33, got %d", len(rows))
	}
}

func TestReadableCache(t *testing.T) {
	s := sample{map[string]string{"__name__": "reserves", "source_url": "https://example.com"}, []float64{1, 2}, []int64{1767225600000, 1767225600123}}
	wire, err := encode(s)
	if err != nil {
		t.Fatal(err)
	}
	a := app{cfg: config{Output: filepath.Join(t.TempDir(), "reserves.jsonl")}}
	if strings.Contains(string(wire), `"source_url"`) || s.Metric["source_url"] != "https://example.com" {
		t.Fatal("collector must omit source_url without changing local labels")
	}
	legacy, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(a.cfg.Output, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	// Upgrade old cache locally without touching receipts or using the network.
	if err = a.appendRows(nil); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(a.cfg.Output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"dates":["2026-01-01T00:00:00Z","2026-01-01T00:00:00.123Z"]`) {
		t.Fatalf("missing readable dates: %s", b)
	}
	rows, err := readRows(a.cfg.Output)
	if err != nil {
		t.Fatal(err)
	}
	if rows[0].Metric["source_url"] != s.Metric["source_url"] {
		t.Fatal("cache lost source_url")
	}
	actual, err := encode(rows[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(actual) != string(wire) {
		t.Fatal("cache display changed collector bytes / receipt hash")
	}
	// A timestamp edit wins over a stale display date.
	b = []byte(strings.ReplaceAll(string(b), "1767225600000", "1769904000000"))
	if err = os.WriteFile(a.cfg.Output, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = a.appendRows(nil); err != nil {
		t.Fatal(err)
	}
	b, err = os.ReadFile(a.cfg.Output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "2026-02-01T00:00:00Z") {
		t.Fatal("dates not regenerated from timestamps")
	}
}

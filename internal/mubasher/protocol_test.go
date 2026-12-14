package mubasher

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"borsax/internal/market"
)

func TestLoginRequest(t *testing.T) {
	got := BuildLoginRequest("user", "secret", "0.0.0.0")
	want := `{"HED": {"VER": "DFN_JSON_3.0", "CL_VER": "11.2221.0.15", "CHNL_ID": 33, "MSG_GRP": 5, "MSG_TYP": 1, "LANG_ID": "EN", "COMPRSSN": 1, "CL_IP": "0.0.0.0"}, "DAT": {"LGN_NME": "user", "PWD": "5ebe2294ecd0e0f08eab7690d2a6ee69", "PWD_NEW": "4528607a29b9615d2ab01107e5b6d913fec409e5251ec25e967d639c776acd7bc54e26498cadb2a6d0a307f37cd247a60a8649574f186ffef799872f7e1fc463"}}` + "\n"
	if got != want {
		t.Fatalf("login request\n got %s\nwant %s", got, want)
	}
	escaped := BuildLoginRequest(`a"b\c`, "secret", "0.0.0.0")
	if !strings.Contains(escaped, `"LGN_NME": "a\"b\\c"`) {
		t.Fatal(escaped)
	}
}

func TestPhoenixEncrypt(t *testing.T) {
	got := phoenixEncryptWith("secret", 65)
	want := []byte{25, 65, 95, 120, 51, 51, 58, 54, 95, 120, 51, 51, 57, 56, 95, 120, 51, 51, 57, 54, 95, 120, 51, 51, 58, 53, 95, 120, 51, 51, 57, 56, 95, 120, 51, 51, 58, 55}
	if got != string(want) {
		t.Fatalf("encrypt mismatch %q", got)
	}
}

func TestSubscribeAndFields(t *testing.T) {
	if got := SubscribeMessage(MsgQuote, "CASE", "COMI", true); got != "1\x1c10\x1cCASE~COMI\n" {
		t.Fatalf("subscribe %q", got)
	}
	if got := SubscribeMessage(MsgDepth, "CASE", "COMI", false); got != "0\x1c25\x1cCASE~COMI\n" {
		t.Fatalf("unsubscribe %q", got)
	}
	payload := field(4, "CASE") + field(3, "COMI") + field(55, "10.5") + field(12, "10") + field(37, "12")
	ex, sym, fields := ParseSymbolFields([]byte(payload))
	if ex != "CASE" || sym != "COMI" || fields[55] != "10.5" {
		t.Fatalf("fields %s %s %v", ex, sym, fields)
	}
	q := FieldsToQuote(ex, sym, fields)
	if q.Last == nil || *q.Last != 10.5 || q.Bid == nil || *q.Bid != 10 || q.Trades == nil || *q.Trades != 12 {
		t.Fatalf("quote %+v", q)
	}
}

func TestDepthAndTrade(t *testing.T) {
	payload := field(4, "CASE") + field(3, "COMI") +
		field(227, "0") + field(228, "0") + field(224, "10") + field(225, "100") +
		field(227, "1") + field(228, "0") + field(224, "11") + field(225, "50")
	ex, sym, levels := ParseDepth([]byte(payload))
	if ex != "CASE" || sym != "COMI" || len(levels) != 1 {
		t.Fatalf("depth %s %s %d", ex, sym, len(levels))
	}
	if levels[0].BidPrice == nil || *levels[0].BidPrice != 10 || *levels[0].AskQty != 50 {
		t.Fatalf("level %+v", levels[0])
	}
	tradePayload := field(4, "CASE") + field(3, "COMI") + field(67, "1") + field(55, "12") + field(56, "5") + field(54, "9")
	tick, ok := ParseTrade([]byte(tradePayload), time.Unix(0, 0).UTC())
	if !ok || tick.Side != "B" || tick.Price == nil || *tick.Price != 12 || tick.Seq == nil || *tick.Seq != 9 {
		t.Fatalf("trade %+v", tick)
	}
}

func TestTradeUsesFeedTime(t *testing.T) {
	loc, err := time.LoadLocation("Africa/Cairo")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, loc)
	payload := field(4, "CASE") + field(3, "COMI") + field(55, "12") + field(53, "10:01:05")
	tick, ok := ParseTrade([]byte(payload), now)
	if !ok {
		t.Fatal("trade")
	}
	want := time.Date(2026, 12, 12, 10, 1, 5, 0, loc)
	if !tick.TS.Equal(want) {
		t.Fatalf("clock %s", tick.TS)
	}
	payload = field(4, "CASE") + field(3, "COMI") + field(55, "12") + field(53, "2026-12-12 10:00:50")
	tick, ok = ParseTrade([]byte(payload), now)
	if !ok || !tick.TS.Equal(time.Date(2026, 12, 12, 10, 0, 50, 0, loc)) {
		t.Fatalf("datetime %s", tick.TS)
	}
	payload = field(4, "CASE") + field(3, "COMI") + field(55, "12") + field(53, "not-a-time")
	tick, ok = ParseTrade([]byte(payload), now)
	if !ok || !tick.TS.Equal(now) {
		t.Fatalf("fallback %s", tick.TS)
	}
}

func TestSVRInf(t *testing.T) {
	ep, err := ParseSVRInf("id,price.example:9006,a,b,tokenvalue,c", "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if ep.Host != "price.example" || ep.Port != 9006 || ep.SSO != "tokenvalue" {
		t.Fatalf("%+v", ep)
	}
}

func TestMasterParse(t *testing.T) {
	raw := []byte(`{"DAT":{"HED":{"TD":"EXCHANGE|SYMBOL|SHRT_DSC"},"DAT":{"TD":["CASE|COMI|CIB","CASE|EAST|Eastern"]}}}`)
	rows, err := ParseMaster(raw, time.Unix(0, 0).UTC())
	if err != nil || len(rows) != 2 || rows[0].Name != "CIB" || rows[1].Symbol != "EAST" {
		t.Fatalf("%v %+v", err, rows)
	}
	wrapped := []byte(`{"HED":{"TD":"EXCHANGE|SYMBOL|SHRT_DSC"},"DAT":{"SRC":[{"TD":["CASE|COMI|CIB"]}]}}`)
	rows, err = ParseMaster(wrapped, time.Unix(0, 0).UTC())
	if err != nil || len(rows) != 1 || rows[0].Symbol != "COMI" {
		t.Fatalf("src %v %+v", err, rows)
	}
}

func TestMixCompression(t *testing.T) {
	inner := []byte(`{"HED":{"MSG_GRP":5,"MSG_TYP":101,"SESN_ID":"abc"},"DAT":{"AUTH_STS":1,"USR_ID":"u"}}`)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("body.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(inner); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	outer := `{"HED":{"COMPRSSN":1},"DAT":{"COMPRESSED_MSG":"` + base64.StdEncoding.EncodeToString(buf.Bytes()) + `"}}`
	msg, err := ParseMixResponse(outer)
	if err != nil {
		t.Fatal(err)
	}
	if asInt(msg.Header["MSG_TYP"]) != 101 || asString(msg.Body["USR_ID"]) != "u" {
		t.Fatalf("%+v", msg)
	}
}

func TestReadContentFrame(t *testing.T) {
	payload := append([]byte{44}, bytes.Repeat([]byte{1}, 40000)...)
	var buf bytes.Buffer
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	buf.Write(hdr[:])
	buf.Write(payload)
	kind, body, err := ReadContentFrame(bufio.NewReader(&buf))
	if err != nil || kind != 44 || len(body) != len(payload)-1 {
		t.Fatalf("%v %d %d", err, kind, len(body))
	}
}

func TestReadFrameUnsignedLength(t *testing.T) {
	payload := bytes.Repeat([]byte{44}, 40000)
	var buf bytes.Buffer
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(payload)))
	buf.Write(hdr[:])
	buf.Write(payload)
	kind, body, err := ReadFrame(bufio.NewReader(&buf))
	if err != nil || kind != 44 || len(body) != len(payload)-1 {
		t.Fatalf("%v %d %d", err, kind, len(body))
	}
}

func TestOHLCRequest(t *testing.T) {
	got := SymbolOHLCBacklog("tok", "CASE", "COMI")
	want := "-43\x1ctok\x1cCASE~COMI\x1c3\x1c1\n"
	if got != want {
		t.Fatalf("%q", got)
	}
	got = SymbolHistory("CASE~COMI~1", "CASE", "COMI", "20160101000000", "20261216000000")
	want = "-44\x1cCASE~COMI~1\x1cCASE~COMI\x1c5\x1c20160101000000\x1c20261216000000\x1c0\x1c-1\n"
	if got != want {
		t.Fatalf("%q", got)
	}
}

func TestQuoteMerge(t *testing.T) {
	dst := market.Quote{Exchange: "CASE", Symbol: "COMI", Last: market.F(1)}
	src := market.Quote{Exchange: "CASE", Symbol: "COMI", Bid: market.F(2), Trades: market.F(4)}
	market.MergeQuote(&dst, &src)
	if dst.Last == nil || *dst.Last != 1 || dst.Bid == nil || *dst.Bid != 2 || dst.Trades == nil || *dst.Trades != 4 {
		t.Fatalf("%+v", dst)
	}
}

func field(tag int, val string) string {
	return string([]byte{byte(tag >> 8), byte(tag)}) + val + string(FS)
}

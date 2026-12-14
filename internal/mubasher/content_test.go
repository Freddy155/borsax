package mubasher

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestParseContentEndpoint(t *testing.T) {
	raw := "rt.example:9005,1,2,3,sso|content.example:9006,0|notes"
	ep, ok := ParseContentEndpoint(raw)
	if !ok || ep.Host != "content.example" || ep.Port != 9006 {
		t.Fatalf("%+v %v", ep, ok)
	}
	if _, ok := ParseContentEndpoint("only-realtime:9005"); ok {
		t.Fatal("first segment is the quote server")
	}
}

func TestFetchMasterStopsWhenCancelled(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := FetchMaster(ctx, nil, srv.URL, "h", "sid", "CASE")
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancel")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fetch ignored cancel")
	}
}

func TestParseOHLCFrameMiss(t *testing.T) {
	if _, ok := ParseOHLCFrame(10, []byte("not a captured ohlc frame")); ok {
		t.Fatal("uncaptured frame must not become bars")
	}
}

func TestContentEndpoint(t *testing.T) {
	rt := Endpoint{Host: "rt.example", Port: 9005, Hostname: "rt.example"}
	adv := "rt.example:9005~content.example:9006,rt2.example:9005~content2.example:9007"
	ep := ContentEndpoint(adv, "only-realtime", rt)
	if ep.Host != "content.example" || ep.Port != 9006 {
		t.Fatalf("%+v", ep)
	}
	ep = ContentEndpoint("", "only-realtime", rt)
	if ep.Host != "rt.example" || ep.Port != 9005 {
		t.Fatalf("fallback %+v", ep)
	}
}

func TestBuildContentAuth(t *testing.T) {
	got := BuildContentAuth("*", "login", "user", "sso")
	want := "150\x02100\x1c22\x02*\x1c24\x0218\x1c1000\x021\x1c9\x021\x1c103\x021\x1c132\x020\x1c20\x02login\x1c19\x02user\x1c134\x02sso\n"
	if got != want {
		t.Fatalf("%q", got)
	}
}

func TestParseOHLCFrame(t *testing.T) {
	payload := []byte(`{"HED":{"HIST":"640|33|30|31|32|38"},"DAT":{"HIST":["20000|1.5|2|0.5|1.25|9"]}}`)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	body := append([]byte("CASE~COMI~1"+string(FS)), buf.Bytes()...)
	bars, ok := ParseOHLCFrame(44, body)
	if !ok || len(bars) != 1 || bars[0].Symbol != "COMI" || bars[0].Close != 1.25 || bars[0].Volume != 9 {
		t.Fatalf("%v %+v", ok, bars)
	}
	want := time.Unix(20000*86400, 0).UTC()
	if !bars[0].Bucket.Equal(want) {
		t.Fatalf("bucket %s", bars[0].Bucket)
	}
}

func TestParseIndices(t *testing.T) {
	raw := []byte(`{"HED":{"ID":"E|S|INSTRUMENT_TYPE|SHRT_DSC"},"DAT":{"ID":["CASE|EGX30|7|EGX 30","CASE|EGX30ETF|86|ETF"]}}`)
	rows, err := ParseIndices(raw, time.Unix(0, 0).UTC())
	if err != nil || len(rows) != 1 || rows[0].Symbol != "EGX30" || rows[0].Kind != "index" || rows[0].Name != "EGX 30" {
		t.Fatalf("%v %+v", err, rows)
	}
}

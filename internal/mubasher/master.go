package mubasher

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"borsax/internal/market"
)

func MasterURL(webContentURL, host string) string {
	if webContentURL != "" {
		return strings.TrimRight(webContentURL, "/") + "/backlog"
	}
	return "https://" + host + "/backlog"
}

func FetchMaster(ctx context.Context, client *http.Client, webContentURL, host, sessionID, exchange string) ([]market.Instrument, error) {
	body, err := postBacklog(ctx, client, webContentURL, host, sessionID, exchange, "TD")
	if err != nil {
		return nil, err
	}
	return ParseMaster(body, time.Now().UTC())
}

// FetchIndices loads the exchange master (file SD). Its ID table is the index
// list. The symbol master (file TD) does not contain EGX30 and the other indexes.
func FetchIndices(ctx context.Context, client *http.Client, webContentURL, host, sessionID, exchange string) ([]market.Instrument, error) {
	body, err := postBacklog(ctx, client, webContentURL, host, sessionID, exchange, "SD")
	if err != nil {
		return nil, err
	}
	return ParseIndices(body, time.Now().UTC())
}

func postBacklog(ctx context.Context, client *http.Client, webContentURL, host, sessionID, exchange, file string) ([]byte, error) {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	reqBody := fmt.Sprintf("22=%s&24=18&1000=1&req=84|EM|%s||%s|%s", sessionID, LanguageID, exchange, file)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, MasterURL(webContentURL, host), strings.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("master %s %s", file, resp.Status)
	}
	return body, nil
}

func mixRoot(raw []byte) (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if dat, ok := doc["DAT"].(map[string]any); ok {
		if _, hed := dat["HED"]; hed {
			return dat, nil
		}
	}
	return doc, nil
}

func ParseMaster(raw []byte, now time.Time) ([]market.Instrument, error) {
	root, err := mixRoot(raw)
	if err != nil {
		return nil, err
	}
	header := PipeHeader(root, "TD")
	if len(header) == 0 {
		return nil, fmt.Errorf("symbol master has no TD header")
	}
	var out []market.Instrument
	for _, row := range PipeRows(root, "TD") {
		fields := ZipPipeRow(header, row)
		ex := strings.TrimSpace(fields["EXCHANGE"])
		sym := strings.TrimSpace(fields["SYMBOL"])
		if ex == "" || sym == "" {
			continue
		}
		name := strings.TrimSpace(fields["SHRT_DSC"])
		if name == "" {
			name = strings.TrimSpace(fields["SYMBOL_DESCRIPTION"])
		}
		if name == "" {
			name = sym
		}
		out = append(out, market.Instrument{
			Exchange:  ex,
			Symbol:    sym,
			Name:      name,
			Meta:      fields,
			UpdatedAt: now,
		})
	}
	return out, nil
}

// ParseIndices reads the ID table of an exchange master. Instrument type 7 is an index.
func ParseIndices(raw []byte, now time.Time) ([]market.Instrument, error) {
	root, err := mixRoot(raw)
	if err != nil {
		return nil, err
	}
	header := PipeHeader(root, "ID")
	if len(header) == 0 {
		return []market.Instrument{}, nil
	}
	out := []market.Instrument{}
	for _, row := range PipeRows(root, "ID") {
		fields := ZipPipeRow(header, row)
		if strings.TrimSpace(fields["INSTRUMENT_TYPE"]) != "7" {
			continue
		}
		ex := strings.ToUpper(strings.TrimSpace(fields["E"]))
		sym := strings.ToUpper(strings.TrimSpace(fields["S"]))
		if ex == "" || sym == "" {
			continue
		}
		name := strings.TrimSpace(fields["SHRT_DSC"])
		if name == "" {
			name = strings.TrimSpace(fields["SYMBOL_DESCRIPTION"])
		}
		if name == "" {
			name = sym
		}
		out = append(out, market.Instrument{
			Exchange:  ex,
			Symbol:    sym,
			Name:      name,
			Kind:      "index",
			Meta:      fields,
			UpdatedAt: now,
		})
	}
	return out, nil
}

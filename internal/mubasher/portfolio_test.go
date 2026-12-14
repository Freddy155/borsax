package mubasher

import "testing"

func TestPortfolioReply(t *testing.T) {
	header := map[string]any{"MSG_GRP": float64(3), "MSG_TYP": float64(102), "CL_REQ_ID": "abcdabcdabcdabcd"}
	if !portfolioReply(header, "abcdabcdabcdabcd") {
		t.Fatal("matching reply")
	}
	if portfolioReply(map[string]any{"MSG_GRP": float64(3), "MSG_TYP": float64(201), "CL_REQ_ID": "abcdabcdabcdabcd"}, "abcdabcdabcdabcd") {
		t.Fatal("buying power is not holdings")
	}
	if portfolioReply(header, "other") {
		t.Fatal("different request")
	}
}

func TestPortfolioRequest(t *testing.T) {
	got := BuildPortfolioRequest("ACC1", "sess", "user", "abcdabcdabcdabcd")
	want := `{"HED": {"VER": "DFN_JSON_3.0", "CL_VER": "11.2221.0.15", "CHNL_ID": 33, "MSG_GRP": 3, "MSG_TYP": 2, "LANG_ID": "EN", "COMPRSSN": 1, "CL_IP": "0.0.0.0", "SESN_ID": "sess", "USR_ID": "user", "CL_REQ_ID": "abcdabcdabcdabcd"}, "DAT": {"SEC_ACC_NUM": "ACC1"}}` + "\n"
	if got != want {
		t.Fatalf("portfolio request\n got %s\nwant %s", got, want)
	}
}

func TestParsePortfolio(t *testing.T) {
	accounts := ParseAccounts(map[string]any{
		"PORTFLS": []any{
			map[string]any{"SEC_ACC_NUM": "A1", "SEC_ACC_STS": "1"},
			map[string]any{"SEC_ACC_STS": "0"},
		},
	})
	if len(accounts) != 1 || accounts[0].Account != "A1" || accounts[0].Status != "1" {
		t.Fatalf("accounts %+v", accounts)
	}
	one := ParseAccounts(map[string]any{"PORTFLS": map[string]any{"SEC_ACC_NUM": "B2"}})
	if len(one) != 1 || one[0].Account != "B2" {
		t.Fatalf("one account %+v", one)
	}
	rows, err := ParseHoldings(map[string]any{
		"PORTFL_HDR": "EXG|SYMBOL|QTY|AVG_CST|LOT_SIZE|MKT_PRI|SYM_SRT_DESC",
		"PORTFL_CNTNT": []any{
			"CASE|COMI|10|5|1|8|CIB",
			"CASE|OLD|0|1|1|1|Zero",
		},
	})
	if err != nil || len(rows) != 1 || rows[0].Symbol != "COMI" || rows[0].Quantity != 10 || rows[0].AvgCost != 5 || rows[0].LotSize != 1 {
		t.Fatalf("holdings %+v %v", rows, err)
	}
	if _, err := ParseHoldings(map[string]any{
		"PORTFL_HDR":   "EXG|SYMBOL|QTY|AVG_CST|LOT_SIZE|MKT_PRI|SYM_SRT_DESC",
		"PORTFL_CNTNT": []any{"CASE|BAD|1|1|1|1"},
	}); err == nil {
		t.Fatal("short row")
	}
	if _, err := ParseHoldings(map[string]any{"PORTFL_CNTNT": []any{"CASE|COMI|1|1|1|1|x"}}); err == nil {
		t.Fatal("missing header")
	}
	empty, err := ParseHoldings(map[string]any{
		"PORTFL_HDR": "EXG|SYMBOL|QTY|AVG_CST|LOT_SIZE|MKT_PRI|SYM_SRT_DESC",
	})
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty book %+v %v", empty, err)
	}
	if rows[0].MarketPrice == nil || *rows[0].MarketPrice != 8 || rows[0].Description != "CIB" || rows[0].Exchange != "CASE" {
		t.Fatalf("fields %+v", rows[0])
	}
}

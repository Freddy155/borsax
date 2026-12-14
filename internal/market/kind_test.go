package market

import "testing"

func TestClassify(t *testing.T) {
	if Classify("egx30", nil, nil) != "index" || Classify("EGX33", nil, nil) != "index" {
		t.Fatal("main index")
	}
	if Classify("COMI", map[string]string{"INST_TYPE": "INDEX"}, nil) != "index" {
		t.Fatal("type")
	}
	if Classify("HRHO", map[string]string{"IS_INDEX": "Y"}, nil) != "index" {
		t.Fatal("flag")
	}
	if Classify("FWRY", nil, []string{"FWRY"}) != "index" {
		t.Fatal("extra")
	}
	if Classify("COMI", nil, nil) != "equity" {
		t.Fatal("equity")
	}
}

package main

import "testing"

func TestCheckDataset(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{`{"users":1000,"users_filenode":22}`, true},
		{`{"users":1000}`, true},
		{`{"users":1000,"users_filenode":21}`, false},
		{`{"users":2000,"users_filenode":22}`, false},
		{`{"users":`, false},
	} {
		if err := checkDataset([]byte(tc.raw), 1000, 22); (err == nil) != tc.valid {
			t.Errorf("摘要 %s 校验结果异常: %v", tc.raw, err)
		}
	}
}

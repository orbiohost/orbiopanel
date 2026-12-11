package limits

import "testing"

func TestAllowance(t *testing.T) {
	small := Parse([]byte(`{"disk_mb":500,"sites":2,"databases":1,"mailboxes":5,"apps":0,"memory_mb":512,"cpu_millis":500}`))
	open := Limits{}
	a := ParseAllowance([]byte(`{"accounts":3,"disk_mb":1000,"sites":10,"memory_mb":1024}`))
	for _, c := range []struct {
		name          string
		allow         Allowance
		before, after []Limits
		want          string
	}{
		{"fits", a, []Limits{small}, []Limits{small, small}, ""},
		{"disk adds up", a, []Limits{small, small}, []Limits{small, small, small}, "allowance_disk"},
		{"no disk limit does not fit in one", a, nil, []Limits{open}, "allowance_disk"},
		{"missing count is the server's maximum", ParseAllowance([]byte(`{"accounts":1,"sites":199}`)), nil, []Limits{open}, "allowance_sites"},
		{"memory is per account", ParseAllowance([]byte(`{"accounts":9,"memory_mb":600}`)), nil, []Limits{small, small}, ""},
		{"default memory counts", ParseAllowance([]byte(`{"accounts":9,"memory_mb":600}`)), nil, []Limits{open}, "allowance_memory"},
		{"nothing set allows nothing", ParseAllowance(nil), nil, []Limits{small}, "allowance_accounts"},
		{"too many may shrink", ParseAllowance([]byte(`{"accounts":1}`)), []Limits{small, small, small}, []Limits{small, small}, ""},
		{"too many may not grow", ParseAllowance([]byte(`{"accounts":1}`)), []Limits{small, small}, []Limits{small, small, small}, "allowance_accounts"},
	} {
		if got := c.allow.Check(Sum(c.before), Sum(c.after)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if !Sum([]Limits{small, open}).DiskUnlimited() || Sum([]Limits{small, small}).DiskUnlimited() {
		t.Error("DiskUnlimited")
	}
}

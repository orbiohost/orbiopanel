package limits

import "encoding/json"

// Allowance is what an administrator lets a reseller give out, added up over
// the reseller's own hosting accounts and their customers'. It counts what
// the accounts may use, not what they do use. Missing: no limit.
type Allowance struct {
	Accounts  int64  `json:"accounts" minimum:"0" maximum:"10000" doc:"Hosting accounts"`
	DiskMB    *int64 `json:"disk_mb,omitempty" minimum:"0" maximum:"1048576000" doc:"Disk space of all accounts together, in MiB"`
	Sites     *int64 `json:"sites,omitempty" minimum:"0" maximum:"1000000"`
	Databases *int64 `json:"databases,omitempty" minimum:"0" maximum:"1000000"`
	Mailboxes *int64 `json:"mailboxes,omitempty" minimum:"0" maximum:"1000000"`
	Apps      *int64 `json:"apps,omitempty" minimum:"0" maximum:"1000000"`
	MemoryMB  *int64 `json:"memory_mb,omitempty" minimum:"128" maximum:"65536" doc:"The most memory one account may have, in MiB"`
	CPUMillis *int64 `json:"cpu_millis,omitempty" minimum:"100" maximum:"64000" doc:"The most CPU one account may have, in thousandths of a core"`
}

// What the agent gives an account whose limits do not say (its
// defaultLimits).
const (
	defaultMemoryMB  = 1024
	defaultCPUMillis = 1000
)

// unlimitedDisk stands for an account without a disk limit in a sum. It is
// more than any allowance, and thousands of them do not overflow.
const unlimitedDisk = int64(1) << 40

// Total is what a set of accounts may use together; memory and CPU are the
// largest of any one account.
type Total struct {
	Accounts, DiskMB, Sites, Databases, Mailboxes, Apps int64
	MemoryMB, CPUMillis                                 int64
}

// DiskUnlimited reports whether an account in the sum has no disk limit.
func (t Total) DiskUnlimited() bool { return t.DiskMB >= unlimitedDisk }

// Sum adds up accounts' limits.
func Sum(accounts []Limits) Total {
	or := func(v *int64, d int64) int64 {
		if v == nil || *v <= 0 {
			return d
		}
		return *v
	}
	t := Total{Accounts: int64(len(accounts))}
	for _, l := range accounts {
		t.DiskMB += or(l.DiskMB, unlimitedDisk)
		t.Sites += l.MaxSites()
		t.Databases += l.MaxDatabases()
		t.Mailboxes += l.MaxMailboxes()
		t.Apps += l.MaxApps()
		t.MemoryMB = max(t.MemoryMB, or(l.MemoryMB, defaultMemoryMB))
		t.CPUMillis = max(t.CPUMillis, or(l.CPUMillis, defaultCPUMillis))
	}
	return t
}

// Check returns "" if a change from before to after fits, or the error code
// of what does not. What was already too much may stay or shrink, so that a
// smaller allowance never blocks the way back under it.
func (a Allowance) Check(before, after Total) string {
	for _, c := range []struct {
		code        string
		most        *int64
		before, now int64
	}{
		{"allowance_accounts", &a.Accounts, before.Accounts, after.Accounts},
		{"allowance_disk", a.DiskMB, before.DiskMB, after.DiskMB},
		{"allowance_sites", a.Sites, before.Sites, after.Sites},
		{"allowance_databases", a.Databases, before.Databases, after.Databases},
		{"allowance_mailboxes", a.Mailboxes, before.Mailboxes, after.Mailboxes},
		{"allowance_apps", a.Apps, before.Apps, after.Apps},
		{"allowance_memory", a.MemoryMB, before.MemoryMB, after.MemoryMB},
		{"allowance_cpu", a.CPUMillis, before.CPUMillis, after.CPUMillis},
	} {
		if c.most != nil && c.now > *c.most && c.now > c.before {
			return c.code
		}
	}
	return ""
}

// ParseAllowance reads the stored form. Nothing stored, or nothing
// readable, allows no accounts.
func ParseAllowance(raw []byte) Allowance {
	var a Allowance
	if len(raw) == 0 || json.Unmarshal(raw, &a) != nil {
		return Allowance{}
	}
	return a
}

// JSON is the stored form.
func (a Allowance) JSON() []byte {
	b, _ := json.Marshal(a) // numbers only: cannot fail
	return b
}

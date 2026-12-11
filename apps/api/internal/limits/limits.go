// Package limits is what a hosting account may use: the shape of
// packages.limits, which is copied to hosting_accounts.limits.
package limits

import "encoding/json"

// The most an account can have of each, whatever its package says. The agent
// and the mail server are built for these numbers.
const (
	MaxSites     = 200
	MaxDatabases = 100
	MaxMailboxes = 500
	MaxApps      = 50
	// DefaultApps applies when nothing is set: every app holds memory.
	DefaultApps = 10
)

// Limits are what a package allows. A count that is missing means the
// server's own maximum, and 0 means none. For the rest, missing means no
// disk limit and the agent's defaults for memory and CPU.
type Limits struct {
	DiskMB    *int64 `json:"disk_mb,omitempty" minimum:"100" maximum:"104857600" doc:"Disk space in MiB; missing: no limit"`
	Sites     *int64 `json:"sites,omitempty" minimum:"0" maximum:"200" doc:"Missing: as many as the server allows"`
	Databases *int64 `json:"databases,omitempty" minimum:"0" maximum:"100" doc:"Missing: as many as the server allows"`
	Mailboxes *int64 `json:"mailboxes,omitempty" minimum:"0" maximum:"500" doc:"Missing: as many as the server allows"`
	Apps      *int64 `json:"apps,omitempty" minimum:"0" maximum:"50" doc:"Missing: 10"`
	MemoryMB  *int64 `json:"memory_mb,omitempty" minimum:"128" maximum:"65536" doc:"Memory of the web server, and of each app, in MiB; missing: 1024"`
	CPUMillis *int64 `json:"cpu_millis,omitempty" minimum:"100" maximum:"64000" doc:"CPU of the web server, and of each app, in thousandths of a core; missing: 1000"`
}

// Parse reads the stored form. Unreadable limits count as none set.
func Parse(raw []byte) Limits {
	var l Limits
	if len(raw) == 0 || json.Unmarshal(raw, &l) != nil {
		return Limits{}
	}
	return l
}

// JSON is the stored form.
func (l Limits) JSON() []byte {
	b, _ := json.Marshal(l) // numbers only: cannot fail
	return b
}

func count(v *int64, unset, most int64) int64 {
	if v == nil {
		return unset
	}
	return min(max(*v, 0), most)
}

// MaxSites is how many sites the account may have.
func (l Limits) MaxSites() int64 { return count(l.Sites, MaxSites, MaxSites) }

// MaxDatabases is how many databases the account may have.
func (l Limits) MaxDatabases() int64 { return count(l.Databases, MaxDatabases, MaxDatabases) }

// MaxMailboxes is how many mailboxes the account may have.
func (l Limits) MaxMailboxes() int64 { return count(l.Mailboxes, MaxMailboxes, MaxMailboxes) }

// MaxApps is how many apps the account may have.
func (l Limits) MaxApps() int64 { return count(l.Apps, DefaultApps, MaxApps) }

// Disk is the disk limit in MiB, 0 for none.
func (l Limits) Disk() int64 {
	if l.DiskMB == nil || *l.DiskMB <= 0 {
		return 0
	}
	return *l.DiskMB
}

// SameResources reports whether nothing changes on the server between the
// two: counts are only checked by the panel.
func (l Limits) SameResources(o Limits) bool {
	eq := func(a, b *int64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }
	return l.Disk() == o.Disk() && eq(l.MemoryMB, o.MemoryMB) && eq(l.CPUMillis, o.CPUMillis)
}

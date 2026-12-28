package jobopts

import (
	"net/url"
	"strings"
)

// ClearM365 removes Microsoft 365 settings from jobs of other kinds.
func (o *Options) ClearM365() {
	o.M365Tenant, o.M365Client, o.M365Secret, o.M365NoMail, o.M365NoOneDrive = "", "", "", false, false
	o.M365Calendar, o.M365SharePoint, o.M365Sites = false, false, nil
	o.M365ExcludeUsers, o.M365ExcludeSites, o.M365ExcludeOneDrive = nil, nil, nil
}

// M365Items lists what a Microsoft 365 job backs up (texts to translate).
func (o Options) M365Items() []string {
	var out []string
	if !o.M365NoMail {
		out = append(out, "Mail")
	}
	if !o.M365NoOneDrive {
		out = append(out, "OneDrive")
	}
	if o.M365Calendar {
		out = append(out, "Calendars and contacts")
	}
	if o.M365SharePoint {
		out = append(out, "SharePoint")
	}
	return out
}

// M365Accounts reports whether a Microsoft 365 job backs up accounts
// (mail, OneDrive, calendars or contacts), not only SharePoint.
func (o Options) M365Accounts() bool {
	return !o.M365NoMail || !o.M365NoOneDrive || o.M365Calendar
}

// NASText describes the share of a NAS job for the console, e.g.
// `\\nas01\data` or `nas01:/volume1/data`.
func (o Options) NASText() string {
	u, err := url.Parse(o.NASURL)
	if err != nil {
		return o.NASURL
	}
	if u.Scheme == "nfs" {
		return u.Host + ":" + u.Path
	}
	return `\\` + u.Host + strings.ReplaceAll(strings.TrimRight(u.Path, "/"), "/", `\`)
}

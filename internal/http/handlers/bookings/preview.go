package bookings

import (
	"bytes"
	"fmt"
	"html/template"
	"net/http"
	"time"

	"github.com/hacker14398/stampr-backend/internal/http/handlers"
)

// Preview handles GET /api/v1/applications/{id}/preview: the filled
// application form as server-rendered HTML for the frontend's preview modal
// (spec §5.6; no PDF in v1). html/template escapes every applicant-supplied
// value. Only the passport's last 4 digits are rendered.
func (h *Handler) Preview(w http.ResponseWriter, r *http.Request) {
	accountID, id, ok := scope(w, r)
	if !ok {
		return
	}
	p, err := h.svc.Preview(r.Context(), accountID, id)
	if err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	var buf bytes.Buffer
	if err := previewTmpl.Execute(&buf, p); err != nil {
		handlers.WriteError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // contains PII
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = buf.WriteTo(w)
}

var previewTmpl = template.Must(template.New("preview").Funcs(template.FuncMap{
	"date": func(t time.Time) string { return t.Format("02 Jan 2006") },
	"inr":  func(p int64) string { return fmt.Sprintf("₹%d.%02d", p/100, p%100) },
	"add":  func(a, b int64) int64 { return a + b },
}).Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Application preview</title>
<style>
body { font-family: system-ui, sans-serif; margin: 0; padding: 16px; color: #1a1a1a; background: #fff; }
h1 { font-size: 1.25rem; margin: 0 0 4px; }
h2 { font-size: 1rem; margin: 24px 0 8px; border-bottom: 1px solid #ddd; padding-bottom: 4px; }
.sub { color: #555; margin: 0; }
dl { display: grid; grid-template-columns: max-content 1fr; gap: 6px 16px; margin: 0; }
dt { color: #555; }
dd { margin: 0; }
</style>
</head>
<body>
<h1>{{.DestinationName}} · {{.VisaTypeName}}</h1>
<p class="sub">Status: {{.UserFacingStatus}}</p>

<h2>Applicant</h2>
<dl>
<dt>Name</dt><dd>{{.FirstName}}{{with .MiddleName}} {{.}}{{end}} {{.LastName}}</dd>
<dt>Date of birth</dt><dd>{{date .DateOfBirth}}</dd>
<dt>Gender</dt><dd>{{.Gender}}</dd>
<dt>Nationality</dt><dd>{{.Nationality}}</dd>
<dt>Passport</dt><dd>{{with .PassportNumberLast4}}•••• {{.}}{{else}}Not provided{{end}}</dd>
<dt>Passport expiry</dt><dd>{{with .PassportExpiryDate}}{{date .}}{{else}}Not provided{{end}}</dd>
<dt>Issuing country</dt><dd>{{with .PassportIssuingCountry}}{{.}}{{else}}Not provided{{end}}</dd>
<dt>Email</dt><dd>{{with .Email}}{{.}}{{else}}Not provided{{end}}</dd>
<dt>Phone</dt><dd>{{with .Phone}}{{.}}{{else}}Not provided{{end}}</dd>
</dl>

<h2>Trip</h2>
<dl>
<dt>Destination</dt><dd>{{.DestinationName}}</dd>
<dt>Visa type</dt><dd>{{.VisaTypeName}}</dd>
<dt>Processing</dt><dd>{{.ProcessingSpeed}}</dd>
{{with .ValidityLabel}}<dt>Validity</dt><dd>{{.}}</dd>{{end}}
{{with .EntryType}}<dt>Entry</dt><dd>{{.}}</dd>{{end}}
</dl>

<h2>Fees</h2>
<dl>
<dt>Service fee</dt><dd>{{inr .ServiceFeePaise}}</dd>
<dt>Embassy fee</dt><dd>{{inr .EmbassyFeePaise}}</dd>
<dt>Total</dt><dd>{{inr (add .ServiceFeePaise .EmbassyFeePaise)}}</dd>
</dl>
</body>
</html>
`))

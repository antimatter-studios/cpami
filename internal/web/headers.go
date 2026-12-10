package web

import "net/http"

// securityHeaders are sent on every answer, before anything else, so an error, a
// JSON body and a page all carry them.
//
// The policy is as tight as the page allows today: no external script, no
// external connection, fonts from Google only, no framing, no referrer. The page
// keeps its CSS and its script inline, so `style-src` and `script-src` allow
// inline; a nonce would be the next step, not a reason to ship no policy.
const securityPolicy = "default-src 'none'; " +
	"style-src 'unsafe-inline' https://fonts.googleapis.com; " +
	"script-src 'unsafe-inline'; " +
	"font-src https://fonts.gstatic.com; " +
	"img-src 'self' data:; " +
	"connect-src 'self'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'; " +
	"base-uri 'none'"

// setSecurityHeaders writes the four headers every answer carries.
func setSecurityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", securityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
}

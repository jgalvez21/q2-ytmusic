package yt

import (
	"net/http"
	"regexp"
	"strings"
	"time"
)

// A browser keeps the cookies YouTube's answers renew, and sends the new ones from then on. So does
// this client: with the first ones for ever, the sign-in could end sooner.

// signInCookies are the names that are the sign-in's.
var signInCookies = regexp.MustCompile(`^(?:(?:__Secure-[13]P)?(?:SIDCC|SIDTS|SIDRTS|SID|APISID)|[HS]SID|SAPISID|LOGIN_INFO)$`)

// skewMin is how far YouTube's clock must be from the Q2's to count: an answer takes some seconds.
const skewMin = time.Minute

// Cookie is the Cookie header as it is now.
func (c *Client) Cookie() string { c.mu.Lock(); defer c.mu.Unlock(); return c.cookie }

func (c *Client) clockSkew() time.Duration { c.mu.Lock(); defer c.mu.Unlock(); return c.skew }

// learn takes YouTube's clock and the renewed sign-in cookies from an answer to a request sent with
// header h. A cookie taken back is kept: an answer that doesn't know the sign-in would end it here.
func (c *Client) learn(h http.Header, res *http.Response) {
	now := c.Now()
	sent := h.Get("Cookie")
	c.mu.Lock()
	if at, err := http.ParseTime(res.Header.Get("Date")); err == nil {
		skew := at.Sub(now)
		if skew.Abs() < skewMin {
			skew = 0
		}
		if (skew-c.skew).Abs() >= skewMin || skew == 0 {
			c.skew = skew
		}
	}
	changed := ""
	if c.cookie != "" && sent != "" {
		cookie := c.cookie
		for _, k := range res.Cookies() {
			if !signInCookies.MatchString(k.Name) || k.Value == "" || k.MaxAge < 0 || k.Domain != "" && !youtubeDomain(k.Domain) ||
				!k.Expires.IsZero() && k.Expires.Before(now.Add(c.skew)) {
				continue
			}
			cookie = withCookie(cookie, k.Name, k.Value)
		}
		if cookie != c.cookie {
			c.cookie, c.sapisid = cookie, sidCookies(cookie)
			changed = cookie
		}
	}
	tell := c.Changed
	c.mu.Unlock()
	if changed != "" && tell != nil {
		tell(changed)
	}
}

// withCookie is the Cookie header with name set to value, in its place or at the end.
func withCookie(header, name, value string) string {
	parts := strings.Split(header, "; ")
	for i, p := range parts {
		if k, _, _ := strings.Cut(p, "="); k == name {
			parts[i] = name + "=" + value
			return strings.Join(parts, "; ")
		}
	}
	return header + "; " + name + "=" + value
}

// CookieNames says which of the cookies that keep a sign-in alive a header has, for the log: names only.
func CookieNames(header string) string {
	vals := ParseCookie(header)
	var has, no []string
	for _, n := range []string{"SID", "SAPISID", "LOGIN_INFO", "__Secure-1PSIDTS", "__Secure-3PSIDTS"} {
		if vals[n] != "" {
			has = append(has, n)
		} else {
			no = append(no, n)
		}
	}
	s := "has " + strings.Join(has, ", ")
	if len(no) > 0 {
		s += "; without " + strings.Join(no, ", ")
	}
	return s
}

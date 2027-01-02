package yt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const inAnswer = `{"responseContext":{"serviceTrackingParams":[{"params":[{"key":"logged_in","value":"1"}]}]},"accountName":{"runs":[{"text":"Ana"}]}}`

// The cookies YouTube renews are sent from then on; taken back, other sites' and unknown ones aren't taken.
func TestRenewedCookies(t *testing.T) {
	var got []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Cookie"))
		for _, c := range []string{"__Secure-1PSIDTS=new; Domain=.youtube.com; Path=/; Secure", "SIDCC=cc; Domain=.youtube.com; Max-Age=1000",
			"SID=; Domain=.youtube.com; Max-Age=0", "LOGIN_INFO=gone; Domain=.youtube.com; Expires=Thu, 01 Jan 1970 00:00:00 GMT",
			"HSID=x; Domain=.google.com", "YSC=x; Domain=.youtube.com"} {
			w.Header().Add("Set-Cookie", c)
		}
		w.Write([]byte(inAnswer))
	}))
	defer s.Close()
	first := "SID=a; SAPISID=b; HSID=h; LOGIN_INFO=l; __Secure-1PSIDTS=old"
	c := New(s.Client(), first, "", "")
	c.MusicBase = s.URL
	told := ""
	c.Changed = func(h string) { told = h }
	for range 2 {
		if name, err := c.Account(context.Background()); name != "Ana" || err != nil {
			t.Fatal(name, err)
		}
	}
	want := "SID=a; SAPISID=b; HSID=h; LOGIN_INFO=l; __Secure-1PSIDTS=new; SIDCC=cc"
	if got[0] != first || got[1] != want || told != want || c.Cookie() != want {
		t.Errorf("sent %q, told %q", got, told)
	}
	if n := CookieNames("SID=secret; SAPISID=secret"); strings.Contains(n, "secret") || n != "has SID, SAPISID; without LOGIN_INFO, __Secure-1PSIDTS, __Secure-3PSIDTS" {
		t.Error(n)
	}
}

// A Q2 whose clock is hours off signs again with YouTube's time.
func TestWrongClock(t *testing.T) {
	asked := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if _, rest, _ := strings.Cut(r.Header.Get("Authorization"), " "); !strings.HasPrefix(rest, strconv.FormatInt(time.Now().Unix()/100, 10)) {
			w.Write([]byte(strings.Replace(inAnswer, `"1"`, `"0"`, 1)))
			return
		}
		w.Write([]byte(inAnswer))
	}))
	defer s.Close()
	c := New(s.Client(), "SID=a; SAPISID=b", "", "")
	c.MusicBase = s.URL
	c.Now = func() time.Time { return time.Now().Add(-5 * time.Hour) }
	if _, err := c.Account(context.Background()); err != nil || asked != 2 {
		t.Errorf("%v after %d", err, asked)
	}
	if _, err := c.Account(context.Background()); err != nil || asked != 3 {
		t.Errorf("then %v after %d", err, asked)
	}
}

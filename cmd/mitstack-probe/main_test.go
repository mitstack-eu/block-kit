package main

// mitstack-probe exits 0 for an answer below 400, a redirect never followed, 1 for 400 or above, a refused connection, a timeout, a certificate its authority did not sign or one with fewer days left than -min-days, and 2 for anything but one URL, or for -ca or -min-days with an http URL.

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/hostca"
	"github.com/mitstack-eu/block-kit/helpers/hostca/hostcatest"
)

func TestProbe_PassesBelow400NeverFollowingARedirectAndFailsOtherwise(t *testing.T) {
	gone := httptest.NewServer(nil)
	gone.Close()
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code, _ := strconv.Atoi(strings.Trim(r.URL.Path, "/"))
		if code == 0 {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Location", gone.URL+"/")
		w.WriteHeader(code)
	}))
	t.Cleanup(app.Close)
	for _, tc := range []struct {
		args, says string
		want       int
	}{
		{app.URL + "/200", "200 OK", 0},
		{app.URL + "/302", "302 Found", 0},
		{app.URL + "/399", "399", 0},
		{app.URL + "/400", "400 Bad Request", 1},
		{app.URL + "/404", "404 Not Found", 1},
		{app.URL + "/500", "500 Internal Server Error", 1},
		{gone.URL + "/", "connection refused", 1},
		{app.URL + "/slow", "Client.Timeout", 1},
		{"", "usage: mitstack-probe <url>", 2},
		{app.URL + "/200 " + app.URL + "/200", "usage: mitstack-probe <url>", 2},
	} {
		out := &bytes.Buffer{}
		if got := run(strings.Fields(tc.args), out, time.Second, time.Now()); got != tc.want || !strings.Contains(out.String(), tc.says) {
			t.Errorf("run(%q) = %d, printing %q; want %d and a line saying %q", tc.args, got, out, tc.want, tc.says)
		}
	}
}

func TestProbe_GivenAnAuthorityPassesOnlyAnAppItsAuthoritySigned(t *testing.T) {
	own, other := t.TempDir(), t.TempDir()
	answer := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	signed, foreign := hostcatest.TLSServer(t, own, "app-web", answer), hostcatest.TLSServer(t, other, "app-web", answer)
	ca := filepath.Join(own, hostca.AuthorityCertFile)
	for _, tc := range []struct {
		args, says string
		want       int
	}{
		{"-ca " + ca + " " + signed.URL + "/", "200 OK", 0},
		{"-ca " + ca + " " + foreign.URL + "/", "certificate signed by unknown authority", 1},
		{"-ca " + filepath.Join(own, "none.crt") + " " + signed.URL + "/", "none.crt", 1},
		{"-ca " + ca + " http://127.0.0.1:9/", "usage: mitstack-probe", 2},
	} {
		out := &bytes.Buffer{}
		if got := run(strings.Fields(tc.args), out, time.Second, time.Now()); got != tc.want || !strings.Contains(out.String(), tc.says) {
			t.Errorf("run(%q) = %d, printing %q; want %d and a line saying %q", tc.args, got, out, tc.want, tc.says)
		}
	}
}

func TestProbe_GivenMinDaysReadsACertificateWithFewerDaysLeftUnhealthyAndNamesItsDaysLeft(t *testing.T) {
	own := t.TempDir()
	app := hostcatest.TLSServer(t, own, "app-web", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	ca := filepath.Join(own, hostca.AuthorityCertFile)
	ends := app.Certificate().NotAfter

	for _, tc := range []struct {
		name     string
		daysLeft int
		want     int
		says     string
	}{
		{"a certificate with 20 days left reads unhealthy", 20, 1, "its certificate has 20 days left, fewer than 21"},
		{"a certificate with 21 days left reads healthy", 21, 0, "its certificate has 21 days left"},
		{"a certificate with 22 days left reads healthy", 22, 0, "its certificate has 22 days left"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			at := ends.Add(-time.Duration(tc.daysLeft)*24*time.Hour - time.Hour)
			args := []string{"-ca", ca, "-min-days", "21", app.URL + "/"}
			out := &bytes.Buffer{}

			got := run(args, out, time.Second, at)

			if got != tc.want || !strings.Contains(out.String(), tc.says) || strings.Count(out.String(), "\n") != 1 {
				t.Errorf("run(%q) at %s = %d, printing %q; want %d and one line saying %q", args, at, got, out, tc.want, tc.says)
			}
		})
	}
}

func TestProbe_GivenMinDaysWithAPlainHTTPAddressOrNoWholeDaysExitsTwoPrintingItsUsage(t *testing.T) {
	for _, args := range []string{
		"-min-days 21 http://127.0.0.1:9/",
		"-min-days 0 https://127.0.0.1:9/",
		"-min-days -3 https://127.0.0.1:9/",
		"-min-days soon https://127.0.0.1:9/",
	} {
		out := &bytes.Buffer{}

		got := run(strings.Fields(args), out, time.Second, time.Now())

		if got != 2 || !strings.Contains(out.String(), "-min-days <days>") {
			t.Errorf("run(%q) = %d, printing %q; want 2 and the usage naming -min-days", args, got, out)
		}
	}
}

// SPDX-License-Identifier: GPL-3.0-or-later

package main_test

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	metadatav1 "github.com/panelarr/meta/gen/panelarr/metadata/v1"
	"github.com/panelarr/meta/sdk/client"
	"github.com/panelarr/meta/sdk/plugin"

	"github.com/panelarr/meta-mangabaka/internal/fixture"
)

// countingProxy is the network profile's proxy: it forwards plain HTTP and
// counts what it carried.
func countingProxy(t *testing.T) (url string, carried *atomic.Int64) {
	t.Helper()
	carried = new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		carried.Add(1)
		out := r.Clone(r.Context())
		out.RequestURI = ""
		res, err := http.DefaultTransport.RoundTrip(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = res.Body.Close() }()
		for k, v := range res.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(res.StatusCode)
		_, _ = io.Copy(w, res.Body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, carried
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

// startPlugin runs the binary standalone on addr, waits until it answers and
// returns its instance ID and a function that stops it.
func startPlugin(t *testing.T, bin, addr string, c client.Client) (id string, stop func()) {
	t.Helper()
	cmd := exec.Command(bin, "--listen", addr)
	cmd.Env = append(cmd.Environ(), "MANGABAKA_DOWNLOAD_DIR="+t.TempDir())
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	t.Cleanup(stop)
	deadline := time.Now().Add(30 * time.Second)
	for {
		h, err := c.Health(context.Background())
		if err == nil {
			if h.GetInstanceId() == "" {
				t.Fatal("Health gives no instance ID")
			}
			return h.GetInstanceId(), stop
		}
		if time.Now().After(deadline) {
			t.Fatalf("the plugin doesn't answer: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func syncDump(ctx context.Context, c client.Client) error {
	st, err := c.Sync(ctx, &metadatav1.SyncRequest{Kind: plugin.KindDump, Force: true})
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	for {
		if _, err := st.Recv(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

// TestRestartedPluginGetsItsProfileBeforeItWorks restarts the plugin between
// two calls made with a network profile. The new process has no profile, so it
// must refuse calls meant for the old one and do nothing until the host has
// set it up again.
func TestRestartedPluginGetsItsProfileBeforeItWorks(t *testing.T) {
	// A plugin that has just started has the default settings, which point at
	// MangaBaka. This build's defaults point at a trap instead: whatever it
	// sends there left without a profile, and nothing leaves this machine. A
	// direct request to the fixtures shows as one the proxy didn't carry.
	var strayed atomic.Int64
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		strayed.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(trap.Close)
	const module = "github.com/panelarr/meta-mangabaka/internal/"
	bin := build(t, "-ldflags",
		"-X "+module+"api.DefaultBaseURL="+trap.URL+" -X "+module+"dump.DefaultBaseURL="+trap.URL+"/v1/database")
	apiSrv, dumpSrv := fixture.NewAPIServer(t), fixture.NewServer(t)
	proxy, carried := countingProxy(t)

	settings, err := structpb.NewStruct(map[string]any{"api_url": apiSrv.URL, "dump_url": dumpSrv.BaseURL()})
	if err != nil {
		t.Fatal(err)
	}
	profile := &metadatav1.NetworkProfile{Name: "vpn", Proxy: &metadatav1.Proxy{Url: proxy}}
	addr := freeAddr(t)
	c := client.Remote("http://"+addr, client.RemoteOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	setUp := func(id string) context.Context {
		t.Helper()
		ictx := client.ExpectInstance(ctx, id)
		if _, err := c.SetSettings(ictx, &metadatav1.SetSettingsRequest{Settings: settings}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetNetworkProfile(ictx, profile); err != nil {
			t.Fatal(err)
		}
		return ictx
	}
	get := func(ctx context.Context) error {
		_, err := c.Get(ctx, &metadatav1.ExternalId{Provider: "mangabaka", Id: "101"})
		return err
	}
	requests := func() int { return len(apiSrv.Requests()) + len(dumpSrv.UserAgents()) }
	allProxied := func(when string) {
		t.Helper()
		if n := strayed.Load(); n != 0 {
			t.Fatalf("%s: %d requests left without the profile", when, n)
		}
		if got, want := carried.Load(), int64(requests()); got != want {
			t.Fatalf("%s: the proxy carried %d of %d requests", when, got, want)
		}
	}

	first, stop := startPlugin(t, bin, addr, c)
	firstCtx := setUp(first)
	if err := get(firstCtx); err != nil {
		t.Fatal(err)
	}
	allProxied("before the restart")
	before := requests()
	if before == 0 {
		t.Fatal("the lookup made no request")
	}

	stop()
	second, _ := startPlugin(t, bin, addr, c)
	if second == first {
		t.Fatalf("the instance ID stayed %q across a restart", first)
	}
	if err := get(firstCtx); !plugin.IsInstanceChanged(err) {
		t.Fatalf("lookup naming the old instance: %v", err)
	}
	if err := syncDump(firstCtx, c); !plugin.IsInstanceChanged(err) {
		t.Fatalf("sync naming the old instance: %v", err)
	}
	if n := requests(); n != before {
		t.Fatalf("refused calls made %d requests", n-before)
	}
	allProxied("after the refused calls")

	secondCtx := setUp(second)
	if err := get(secondCtx); err != nil {
		t.Fatal(err)
	}
	if err := syncDump(secondCtx, c); err != nil {
		t.Fatal(err)
	}
	if requests() == before {
		t.Fatal("the calls after the setup made no request")
	}
	allProxied("after the setup")
}

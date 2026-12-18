package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func credentials(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) > 8192 {
		return ""
	}
	token := strings.TrimSpace(string(raw))
	for _, c := range token {
		if c < 33 || c > 126 {
			return ""
		}
	}
	return token
}

func client() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			MaxResponseHeaderBytes: 16384,
			DisableCompression:     true,
			IdleConnTimeout:        60 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func endpoint(raw string, allowHTTP bool) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.Fragment != "" || u.Path != "" || (u.Scheme != "https" && !(u.Scheme == "http" && allowHTTP)) {
		return "", false
	}
	u.Path = "/v1/chat/completions"
	return u.String(), true
}

func main() {
	url, valid := endpoint(os.Getenv("GATEWAY_ORIGIN"), os.Getenv("ALLOW_HTTP") == "true")
	path := os.Getenv("TOKEN_FILE")
	if !valid || credentials(path) == "" {
		log.Fatal("supply a gateway origin without a path and a readable token file")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	c := client()
	defer c.CloseIdleConnections()
	if mode := os.Getenv("ONCE"); mode != "" {
		switch mode {
		case "normal", "slow", "drop", "retry":
		default:
			log.Fatal("unsupported fixture mode")
		}
		ctx, stop := context.WithTimeout(ctx, 15*time.Second)
		r := run(ctx, c, url, credentials(path), mode)
		stop()
		fmt.Printf("outcome=%s duration=%s first_content_seen=%t\n", names[r.status], r.elapsed, r.seen)
		expected := complete
		if mode == "drop" {
			expected = partial
		}
		if r.status != expected || !r.seen {
			os.Exit(1)
		}
		return
	}
	m := &registry{}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", m)
	mux.HandleFunc("GET /live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	server := &http.Server{
		Addr: ":9091", Handler: mux, ReadHeaderTimeout: 3 * time.Second,
		WriteTimeout: 4 * time.Second, IdleTimeout: 15 * time.Second,
		MaxHeaderBytes: 8192, ErrorLog: log.New(io.Discard, "", 0),
	}
	go func() {
		if err := server.ListenAndServe(); err != http.ErrServerClosed {
			log.Fatal("metrics listener failed")
		}
	}()
	// A slow collector cannot stall sampling. Bound both backlog and
	// per-export time. Count dropped exports in the same failure series.
	queue := make(chan result, 8)
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		for r := range queue {
			m.exported(export(ctx, c, r))
		}
	}()
	timer := time.NewTimer(rand.N(5 * time.Second))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			close(queue)
			<-drained
			grace, stop := context.WithTimeout(context.Background(), 4*time.Second)
			defer stop()
			_ = server.Shutdown(grace)
			return
		case <-timer.C:
			key := credentials(path)
			r := result{status: denied, start: time.Now()}
			if key != "" {
				attempt, stop := context.WithTimeout(ctx, 15*time.Second)
				r = run(attempt, c, url, key, "normal")
				stop()
			}
			if ctx.Err() == nil {
				m.observe(r)
				select {
				case queue <- r:
				default:
					m.exported(false)
				}
			}
			timer.Reset(30*time.Second + rand.N(5*time.Second))
		}
	}
}

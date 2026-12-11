package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: container-command hold|spin|http|hostname-http|instance-http|log-http|env-http|serve|files-http|relay-http|probe-http|log|log-until|log-after|touch|print|resolve|sleep|stdin-echo")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "hold":
		for {
			time.Sleep(time.Hour)
		}
	case "spin":
		// Keep one core busy, so the container uses all the CPU its limit allows.
		for spin := 0; ; spin++ {
			_ = spin
		}
	case "http":
		if len(os.Args) < 4 || len(os.Args) > 5 {
			fmt.Fprintln(os.Stderr, "usage: container-command http PORT RESPONSE [START_DELAY_SECONDS]")
			os.Exit(2)
		}
		port, err := strconv.Atoi(os.Args[2])
		if err != nil || port < 1 || port > 65535 {
			fmt.Fprintf(os.Stderr, "invalid HTTP port %q\n", os.Args[2])
			os.Exit(2)
		}
		if len(os.Args) == 5 {
			seconds, err := strconv.Atoi(os.Args[4])
			if err != nil || seconds < 0 {
				fmt.Fprintf(os.Stderr, "invalid HTTP start delay %q\n", os.Args[4])
				os.Exit(2)
			}
			time.Sleep(time.Duration(seconds) * time.Second)
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, os.Args[3])
		})
		if err := http.ListenAndServe(fmt.Sprintf(":%d", port), handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "hostname-http":
		// An HTTP server that answers every request with the container's
		// hostname.
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: container-command hostname-http PORT")
			os.Exit(2)
		}
		hostname, err := os.Hostname()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, hostname)
		})
		if err := http.ListenAndServe(":"+os.Args[2], handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "instance-http":
		// An HTTP server that logs the host it serves as when it starts and
		// answers every request with that host, holding a request for the
		// milliseconds its hold query parameter names first. hold=open sends
		// the host and a newline at once and holds the request until the
		// client hangs up, so a client knows the instance holds its request.
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: container-command instance-http PORT")
			os.Exit(2)
		}
		hostname, err := os.Hostname()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("hold") == "open" {
				_, _ = io.WriteString(w, hostname+"\n")
				_ = http.NewResponseController(w).Flush()
				<-r.Context().Done()
				return
			}
			if hold := r.URL.Query().Get("hold"); hold != "" {
				ms, err := strconv.Atoi(hold)
				if err != nil || ms < 0 {
					http.Error(w, "invalid hold "+hold, http.StatusBadRequest)
					return
				}
				time.Sleep(time.Duration(ms) * time.Millisecond)
			}
			_, _ = io.WriteString(w, hostname)
		})
		listener, err := net.Listen("tcp", ":"+os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("serving as " + hostname)
		if err := http.Serve(listener, handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "log-http":
		// An HTTP server that writes LINE to stdout once it listens and
		// answers every request with "ok".
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command log-http PORT LINE")
			os.Exit(2)
		}
		listener, err := net.Listen("tcp", ":"+os.Args[2])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(os.Args[3])
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok")
		})
		if err := http.Serve(listener, handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "env-http":
		// An HTTP server that answers every request with the value of the
		// environment variable NAME.
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command env-http PORT NAME")
			os.Exit(2)
		}
		value := os.Getenv(os.Args[3])
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, value)
		})
		if err := http.ListenAndServe(":"+os.Args[2], handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "health-http":
		// An HTTP server that answers / with RESPONSE and /healthz with 200
		// until a POST to /unhealthy, after which /healthz answers 503.
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command health-http PORT RESPONSE")
			os.Exit(2)
		}
		var unhealthy atomic.Bool
		mux := http.NewServeMux()
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, os.Args[3]) })
		mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
			if unhealthy.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		})
		mux.HandleFunc("POST /unhealthy", func(http.ResponseWriter, *http.Request) {
			fmt.Println("unhealthy")
			unhealthy.Store(true)
		})
		if err := http.ListenAndServe(":"+os.Args[2], mux); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "serve":
		// An HTTP server that answers every request with RESPONSE and writes
		// one access-log line per request to stdout.
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command serve PORT RESPONSE")
			os.Exit(2)
		}
		port, err := strconv.Atoi(os.Args[2])
		if err != nil || port < 1 || port > 65535 {
			fmt.Fprintf(os.Stderr, "invalid HTTP port %q\n", os.Args[2])
			os.Exit(2)
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Printf("%s %s\n", r.Method, r.URL.Path)
			_, _ = io.WriteString(w, os.Args[3])
		})
		if err := http.ListenAndServe(fmt.Sprintf(":%d", port), handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "files-http":
		// An HTTP server over its environment and a directory: GET /env/NAME
		// answers the variable's value (404 when unset), PUT /files/PATH
		// writes the body to ROOT/PATH, GET /files/PATH answers the file, and
		// GET /identity-token relays a managed identity token request.
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command files-http PORT ROOT")
			os.Exit(2)
		}
		port, err := strconv.Atoi(os.Args[2])
		if err != nil || port < 1 || port > 65535 {
			fmt.Fprintf(os.Stderr, "invalid HTTP port %q\n", os.Args[2])
			os.Exit(2)
		}
		root := os.Args[3]
		mux := http.NewServeMux()
		mux.HandleFunc("GET /env/{name}", func(w http.ResponseWriter, r *http.Request) {
			value, ok := os.LookupEnv(r.PathValue("name"))
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, value)
		})
		mux.HandleFunc("GET /files/{path...}", func(w http.ResponseWriter, r *http.Request) {
			data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(r.PathValue("path"))))
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			_, _ = w.Write(data)
		})
		mux.HandleFunc("PUT /files/{path...}", func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			name := filepath.Join(root, filepath.FromSlash(r.PathValue("path")))
			if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if err := os.WriteFile(name, data, 0o644); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusCreated)
		})
		// GET /identity-token asks the platform's managed identity endpoint
		// for a token, as app code does: the query names the resource and
		// identity, and the request presents IDENTITY_HEADER unless the query
		// names another identity-header to present. It answers with the
		// endpoint's own status and body.
		mux.HandleFunc("GET /identity-token", func(w http.ResponseWriter, r *http.Request) {
			endpoint, ok := os.LookupEnv("IDENTITY_ENDPOINT")
			if !ok {
				http.Error(w, "IDENTITY_ENDPOINT is not set", http.StatusNotFound)
				return
			}
			q := r.URL.Query()
			header := os.Getenv("IDENTITY_HEADER")
			if q.Has("identity-header") {
				header = q.Get("identity-header")
				q.Del("identity-header")
			}
			q.Set("api-version", "2019-08-01")
			req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, endpoint+"?"+q.Encode(), nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			req.Header.Set("X-IDENTITY-HEADER", header)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
		})
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "files-http")
		})
		if err := http.ListenAndServe(fmt.Sprintf(":%d", port), mux); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "relay-http":
		// An HTTP server that, per request, sends PAYLOAD and CRLF to the TCP
		// ADDRESS and answers with the first line that comes back, or 502
		// when the exchange fails.
		if len(os.Args) != 5 {
			fmt.Fprintln(os.Stderr, "usage: container-command relay-http PORT ADDRESS PAYLOAD")
			os.Exit(2)
		}
		port, err := strconv.Atoi(os.Args[2])
		if err != nil || port < 1 || port > 65535 {
			fmt.Fprintf(os.Stderr, "invalid HTTP port %q\n", os.Args[2])
			os.Exit(2)
		}
		handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, err := net.DialTimeout("tcp", os.Args[3], 2*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.WriteString(conn, os.Args[4]+"\r\n"); err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			_, _ = io.WriteString(w, line)
		})
		if err := http.ListenAndServe(fmt.Sprintf(":%d", port), handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "probe-http":
		if len(os.Args) != 5 {
			fmt.Fprintln(os.Stderr, "usage: container-command probe-http URL EXPECTED_RESPONSE TIMEOUT_SECONDS")
			os.Exit(2)
		}
		timeoutSeconds, err := strconv.Atoi(os.Args[4])
		if err != nil || timeoutSeconds < 1 {
			fmt.Fprintf(os.Stderr, "invalid timeout seconds %q\n", os.Args[4])
			os.Exit(2)
		}
		client := &http.Client{Timeout: 500 * time.Millisecond}
		deadline := time.Now().Add(time.Duration(timeoutSeconds) * time.Second)
		for {
			response, requestErr := client.Get(os.Args[2])
			if requestErr == nil {
				body, readErr := io.ReadAll(response.Body)
				_ = response.Body.Close()
				if readErr == nil && response.StatusCode == http.StatusOK && string(body) == os.Args[3] {
					fmt.Println(os.Args[3])
					return
				}
			}
			if time.Now().After(deadline) {
				fmt.Fprintf(os.Stderr, "probe %s did not return %q\n", os.Args[2], os.Args[3])
				os.Exit(1)
			}
			time.Sleep(100 * time.Millisecond)
		}
	case "log":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: container-command log MESSAGE [SECONDS]")
			os.Exit(2)
		}
		fmt.Println(os.Args[2])
		if len(os.Args) >= 4 {
			seconds, err := strconv.Atoi(os.Args[3])
			if err != nil || seconds < 0 {
				fmt.Fprintf(os.Stderr, "invalid sleep seconds %q\n", os.Args[3])
				os.Exit(2)
			}
			time.Sleep(time.Duration(seconds) * time.Second)
		}
	case "log-until":
		// Announce MESSAGE, then hold until PATH exists, so whoever started
		// the workload decides when it ends by creating PATH.
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command log-until MESSAGE PATH")
			os.Exit(2)
		}
		fmt.Println(os.Args[2])
		for {
			if _, err := os.Stat(os.Args[3]); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	case "log-after":
		// Hold until PATH exists, then write MESSAGE, so a reader attached in
		// the meantime sees output written after it attached.
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command log-after PATH MESSAGE")
			os.Exit(2)
		}
		for {
			if _, err := os.Stat(os.Args[2]); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		fmt.Println(os.Args[3])
	case "touch":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: container-command touch PATH")
			os.Exit(2)
		}
		if err := os.WriteFile(os.Args[2], nil, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "print":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: container-command print MESSAGE")
			os.Exit(2)
		}
		fmt.Print(os.Args[2])
	case "resolve":
		if len(os.Args) < 4 {
			fmt.Fprintln(os.Stderr, "usage: container-command resolve HOST TIMEOUT_SECONDS [MESSAGE] [HOLD_SECONDS]")
			os.Exit(2)
		}
		timeoutSeconds, err := strconv.Atoi(os.Args[3])
		if err != nil || timeoutSeconds < 0 {
			fmt.Fprintf(os.Stderr, "invalid timeout seconds %q\n", os.Args[3])
			os.Exit(2)
		}
		message := "resolved " + os.Args[2]
		if len(os.Args) >= 5 {
			message = os.Args[4]
		}
		deadline := time.Now().Add(time.Duration(timeoutSeconds) * time.Second)
		for {
			addrs, err := net.LookupHost(os.Args[2])
			if err == nil && len(addrs) > 0 {
				fmt.Println(message)
				if len(os.Args) >= 6 {
					holdSeconds, err := strconv.Atoi(os.Args[5])
					if err != nil || holdSeconds < 0 {
						fmt.Fprintf(os.Stderr, "invalid hold seconds %q\n", os.Args[5])
						os.Exit(2)
					}
					time.Sleep(time.Duration(holdSeconds) * time.Second)
				}
				return
			}
			if time.Now().After(deadline) {
				fmt.Fprintf(os.Stderr, "resolve %s timed out\n", os.Args[2])
				os.Exit(1)
			}
			time.Sleep(100 * time.Millisecond)
		}
	case "sleep":
		if len(os.Args) != 3 {
			fmt.Fprintln(os.Stderr, "usage: container-command sleep SECONDS")
			os.Exit(2)
		}
		seconds, err := strconv.Atoi(os.Args[2])
		if err != nil || seconds < 0 {
			fmt.Fprintf(os.Stderr, "invalid sleep seconds %q\n", os.Args[2])
			os.Exit(2)
		}
		time.Sleep(time.Duration(seconds) * time.Second)
	case "stdin-echo":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		os.Exit(2)
	}
}

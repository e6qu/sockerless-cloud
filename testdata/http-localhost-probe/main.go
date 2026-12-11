package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: http-localhost-probe server|probe|probe-retry|readiness|liveness|probe-once|after-sidecar|relay-local|echo-request|echo-headers|log-request|metadata|teapot|cut-short [MESSAGE]")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "server":
		http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok")
		})
		if err := http.ListenAndServe(":9090", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "probe":
		http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			client := &http.Client{Timeout: 500 * time.Millisecond}
			resp, err := client.Get("http://127.0.0.1:9090/")
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, "sidecar-missing")
				return
			}
			_ = resp.Body.Close()
			_, _ = io.WriteString(w, "cloudrun-sidecar-ok")
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "readiness":
		// An HTTP server on :8080 whose /ready readiness endpoint passes until
		// a request to /unready makes it fail the next three probes. /unready
		// answers once two of those failures went out, and any other path
		// answers with the probes passed since the last /unready.
		var mu sync.Mutex
		failed := sync.NewCond(&mu)
		pending, failures, passes := 0, 0, 0
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			switch r.URL.Path {
			case "/ready":
				if pending > 0 {
					pending--
					failures++
					failed.Broadcast()
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				passes++
				_, _ = io.WriteString(w, "ready")
			case "/unready":
				pending, failures, passes = 3, 0, 0
				for failures < 2 {
					failed.Wait()
				}
				_, _ = io.WriteString(w, "unready")
			default:
				_, _ = fmt.Fprintf(w, "passes=%d", passes)
			}
		})
		if err := http.ListenAndServe(":8080", handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "liveness":
		// An HTTP server on :8080 whose /healthz liveness endpoint passes until
		// a request to /wedge wedges it. /wedge answers only once the process
		// receives SIGTERM, with "terminated", so a SIGKILL leaves it
		// unanswered; any other path answers with the process's own ID.
		raw := make([]byte, 8)
		_, _ = rand.Read(raw)
		id := hex.EncodeToString(raw)
		terminated := make(chan os.Signal, 1)
		signal.Notify(terminated, syscall.SIGTERM)
		var mu sync.Mutex
		wedged := false
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/healthz":
				mu.Lock()
				defer mu.Unlock()
				if wedged {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				_, _ = io.WriteString(w, "alive")
			case "/wedge":
				mu.Lock()
				wedged = true
				mu.Unlock()
				<-terminated
				_, _ = io.WriteString(w, "terminated")
			default:
				_, _ = io.WriteString(w, id)
			}
		})
		if err := http.ListenAndServe(":8080", handler); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "probe-retry":
		// Long-lived HTTP server on :8080 that, on each request, retries
		// connecting to the sidecar on localhost:9090 for up to 10s before
		// answering — tolerates a sidecar still coming up when the first
		// invocation arrives (App Service / Cloud Run sidecar startup).
		message := "sidecar-ok"
		if len(os.Args) >= 3 {
			message = os.Args[2]
		}
		http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			client := &http.Client{Timeout: 500 * time.Millisecond}
			deadline := time.Now().Add(10 * time.Second)
			for {
				resp, err := client.Get("http://127.0.0.1:9090/")
				if err == nil {
					_ = resp.Body.Close()
					_, _ = io.WriteString(w, message)
					return
				}
				if time.Now().After(deadline) {
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, "sidecar-missing")
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "relay-local":
		// Long-lived HTTP server on :8080 that relays GET /PORT/PATH to
		// http://127.0.0.1:PORT/PATH and answers with its status and body,
		// retrying for up to 10s while nothing listens on PORT yet.
		http.HandleFunc("GET /{port}/{path...}", func(w http.ResponseWriter, r *http.Request) {
			client := &http.Client{Timeout: 500 * time.Millisecond}
			target := "http://127.0.0.1:" + r.PathValue("port") + "/" + r.PathValue("path")
			deadline := time.Now().Add(10 * time.Second)
			for {
				resp, err := client.Get(target)
				if err == nil {
					body, readErr := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if readErr != nil {
						http.Error(w, readErr.Error(), http.StatusBadGateway)
						return
					}
					w.WriteHeader(resp.StatusCode)
					_, _ = w.Write(body)
					return
				}
				if time.Now().After(deadline) {
					http.Error(w, err.Error(), http.StatusBadGateway)
					return
				}
				time.Sleep(100 * time.Millisecond)
			}
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "echo-request":
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprintf(w, "%s %s", r.Method, r.URL.RequestURI())
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "echo-headers":
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(r.Header)
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "log-request":
		// Write each request line to stdout as well as answering with it, so
		// the platform's log collection shows which requests reached it.
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			line := fmt.Sprintf("%s %s", r.Method, r.URL.RequestURI())
			fmt.Println(line)
			_, _ = io.WriteString(w, line)
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "log-cloudevent":
		// Write each binary-mode CloudEvent it receives to stdout as one line,
		// "CLOUDEVENT " and a JSON object of its ce-* attributes and data, so
		// the platform's log collection shows which events reached it.
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			attributes := map[string]string{}
			for name, values := range r.Header {
				if strings.HasPrefix(strings.ToLower(name), "ce-") {
					attributes[strings.ToLower(name)] = values[0]
				}
			}
			attributes["content-type"] = r.Header.Get("Content-Type")
			line, err := json.Marshal(map[string]any{"attributes": attributes, "data": string(body)})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			fmt.Println("CLOUDEVENT " + string(line))
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "metadata":
		// Answers each request with the value the metadata server holds at the
		// request's path under /computeMetadata/v1, read the way a Google client
		// library reads it: from metadata.google.internal with Metadata-Flavor:
		// Google.
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			req, err := http.NewRequestWithContext(r.Context(), http.MethodGet,
				"http://metadata.google.internal/computeMetadata/v1"+r.URL.Path, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			req.Header.Set("Metadata-Flavor", "Google")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "teapot":
		// Answers every request with a status, a header and a body of its
		// own, so a front end that rewrites any of them shows.
		http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Workload", "teapot")
			w.WriteHeader(http.StatusTeapot)
			_, _ = io.WriteString(w, "short and stout")
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "cut-short":
		// Answers 200 with the first chunk of a chunked body, "partial", and
		// closes the connection before the body ends, so a front end that
		// relays the answer has to end its own response short too.
		http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			conn, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			defer conn.Close()
			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nTransfer-Encoding: chunked\r\n\r\n7\r\npartial\r\n")
			_ = buf.Flush()
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "after-sidecar":
		// Checks once, as it starts, that the sidecar on localhost:9090 is
		// listening, and exits if it is not; otherwise answers every request
		// with MESSAGE on :8080. It serves only when it starts after the
		// sidecar is up.
		message := "sidecar-started-first"
		if len(os.Args) >= 3 {
			message = os.Args[2]
		}
		conn, err := net.DialTimeout("tcp", "127.0.0.1:9090", 500*time.Millisecond)
		if err != nil {
			fmt.Fprintln(os.Stderr, "sidecar-missing:", err)
			os.Exit(1)
		}
		_ = conn.Close()
		http.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, message)
		})
		if err := http.ListenAndServe(":8080", nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	case "probe-once":
		message := "cloudrun-job-sidecar-ok"
		if len(os.Args) >= 3 {
			message = os.Args[2]
		}
		client := &http.Client{Timeout: 500 * time.Millisecond}
		deadline := time.Now().Add(10 * time.Second)
		for {
			resp, err := client.Get("http://127.0.0.1:9090/")
			if err == nil {
				_ = resp.Body.Close()
				fmt.Println(message)
				return
			}
			if time.Now().After(deadline) {
				fmt.Fprintln(os.Stderr, "sidecar-missing")
				os.Exit(1)
			}
			time.Sleep(100 * time.Millisecond)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", os.Args[1])
		os.Exit(2)
	}
}

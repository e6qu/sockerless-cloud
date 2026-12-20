package main

import (
	"net/http"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

// Amazon API Gateway, AWS Amplify and AWS AppConfig all tag through
// /tags/{resourceArn}, each on its own endpoint host. The simulator serves
// every service on one mux, so the routes dispatch on the service the request
// is signed for, which names the endpoint the client meant.
var tagsRouteHandlers = map[string]map[string]http.HandlerFunc{}

// tagsRoute mounts handler for method on /tags/{resourceArn...} for requests
// signed for service.
func tagsRoute(service, method string, handler http.HandlerFunc) {
	if tagsRouteHandlers[method] == nil {
		tagsRouteHandlers[method] = map[string]http.HandlerFunc{}
	}
	tagsRouteHandlers[method][service] = handler
}

func registerTagsRoutes(srv *sim.Server) {
	for method, byService := range tagsRouteHandlers {
		srv.HandleFunc(method+" /tags/{resourceArn...}", func(w http.ResponseWriter, r *http.Request) {
			handler, ok := byService[sigv4Service(r)]
			if !ok {
				http.NotFound(w, r)
				return
			}
			handler(w, r)
		})
	}
}

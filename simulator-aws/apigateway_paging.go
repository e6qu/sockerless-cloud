package main

import (
	"net/http"
	"strconv"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/listq"
)

// apigwWritePage answers a REST API list with the page `position` and
// `limit` select: 25 items unless the caller asks for more, at most 500,
// with `position` naming where the next page starts.
func apigwWritePage[T any](w http.ResponseWriter, r *http.Request, all []T, key func(T) string) {
	q := r.URL.Query()
	limit := 0
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid limit specified")
			return
		}
		limit = n
	}
	position := q.Get("position")
	page, next, err := listq.KeyPage(sortBy(all, key), key, position, limit, 25, 500)
	if err != nil {
		AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "Invalid position specified")
		return
	}
	out := map[string]any{"item": page}
	if next != "" {
		out["position"] = next
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

// apigwWriteApiPage pages the items one REST API keeps in store under
// `<restApiId>/`.
func apigwWriteApiPage[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T], key func(T) string) {
	apiId := sim.PathParam(r, "restApiId")
	if !apigwRequireRestAPI(w, apiId) {
		return
	}
	out := apigwListItems(store, apiId)
	if out == nil {
		out = []T{}
	}
	apigwWritePage(w, r, out, key)
}

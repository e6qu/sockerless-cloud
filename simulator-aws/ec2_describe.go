package main

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Refuse a named resource that does not exist; with none named, answer every
// resource sorted by ID.
func ec2DescribeEach[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T], param, notFoundCode, notFoundFormat string, id, fieldsXML func(T) string, action, set string) {
	ids := ec2ParamList(r, param)
	results := make([]T, 0)
	if len(ids) > 0 {
		for _, want := range ids {
			item, ok := store.Get(want)
			if !ok {
				ec2ErrorXML(w, notFoundCode, fmt.Sprintf(notFoundFormat, want), http.StatusBadRequest)
				return
			}
			results = append(results, item)
		}
	} else {
		results = append(results, store.List()...)
	}
	sort.Slice(results, func(i, j int) bool { return id(results[i]) < id(results[j]) })
	ec2WriteResponse(w, action, "<"+set+">"+ec2ItemsXML(results, fieldsXML)+"</"+set+">")
}

// Sorted by ID; a named resource that does not exist is refused.
func ec2DescribeMatching[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T], param, notFoundCode, notFoundFormat string, id func(T) string, matches func(T, map[string][]string) bool, fieldsXML func(T) string, action, set string) {
	ids := ec2ParamList(r, param)
	for _, want := range ids {
		if _, ok := store.Get(want); !ok {
			ec2ErrorXML(w, notFoundCode, fmt.Sprintf(notFoundFormat, want), http.StatusBadRequest)
			return
		}
	}
	filters := ec2Filters(r)
	list := store.List()
	sort.Slice(list, func(i, j int) bool { return id(list[i]) < id(list[j]) })
	results := make([]T, 0, len(list))
	for _, item := range list {
		if len(ids) > 0 && !ec2StrInValues(id(item), ids) {
			continue
		}
		if matches(item, filters) {
			results = append(results, item)
		}
	}
	ec2WriteResponse(w, action, "<"+set+">"+ec2ItemsXML(results, fieldsXML)+"</"+set+">")
}

func ec2DescribePaged[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T], param string, id, fieldsXML func(T) string, action, set string) {
	ids := ec2ParamList(r, param)
	results := make([]T, 0)
	for _, item := range store.List() {
		if len(ids) > 0 && !ec2StrInValues(id(item), ids) {
			continue
		}
		results = append(results, item)
	}
	results, nextToken, pageOK := awsKeyPage(w, ec2BadToken, results, id, r.FormValue("NextToken"), ec2AtoiOr(r.FormValue("MaxResults"), 0), 0)
	if !pageOK {
		return
	}
	ec2WriteResponse(w, action, "<"+set+">"+ec2ItemsXML(results, fieldsXML)+"</"+set+">"+ec2NextTokenXML(nextToken))
}

// ec2DescribeUnder writes the resources the list parameter names, or all of them, narrowed to the parent the
// parent parameter names when the request names one.
func ec2DescribeUnder[T any](w http.ResponseWriter, r *http.Request, list []T, idsParam, parentParam string, keys func(T) (id, parent string), fieldsXML func(T) string, action, set string) {
	ids := ec2ParamList(r, idsParam)
	parentID := r.FormValue(parentParam)
	var kept []T
	for _, it := range list {
		id, parent := keys(it)
		if (len(ids) == 0 || ec2StrInValues(id, ids)) && (parentID == "" || parent == parentID) {
			kept = append(kept, it)
		}
	}
	ec2WriteResponse(w, action, "<"+set+">"+ec2ItemsXML(kept, fieldsXML)+"</"+set+">")
}

// ec2DescribeChildren writes the children of the parent the parent parameter names, refusing a parent that does not exist.
func ec2DescribeChildren[P, C any](w http.ResponseWriter, r *http.Request, parents sim.Store[P], parentParam, notFoundCode, notFoundFormat string, children []C, parentOf, fieldsXML func(C) string, action, set string) {
	parentID := r.FormValue(parentParam)
	if _, ok := ec2Find(w, parents, parentID, notFoundCode, notFoundFormat); !ok {
		return
	}
	var kept []C
	for _, c := range children {
		if parentOf(c) == parentID {
			kept = append(kept, c)
		}
	}
	ec2WriteResponse(w, action, "<"+set+">"+ec2ItemsXML(kept, fieldsXML)+"</"+set+">")
}

func ec2ItemsXML[T any](items []T, fieldsXML func(T) string) string {
	var b strings.Builder
	for _, item := range items {
		b.WriteString("<item>")
		b.WriteString(fieldsXML(item))
		b.WriteString("</item>")
	}
	return b.String()
}

// Refuse a named resource that does not exist; with none named, filter all.
func ec2NamedOrMatching[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T], param, notFoundCode, notFoundFormat string, matches func(T, map[string][]string) bool) ([]T, bool) {
	ids := ec2ParamList(r, param)
	var out []T
	if len(ids) > 0 {
		for _, want := range ids {
			item, ok := store.Get(want)
			if !ok {
				ec2ErrorXML(w, notFoundCode, fmt.Sprintf(notFoundFormat, want), http.StatusBadRequest)
				return nil, false
			}
			out = append(out, item)
		}
		return out, true
	}
	filters := ec2Filters(r)
	for _, item := range store.List() {
		if matches(item, filters) {
			out = append(out, item)
		}
	}
	return out, true
}

// ec2ParamKey pairs a request list parameter with the field of a resource it
// names. A key with a notFoundCode refuses a value no resource has, with the
// message notFoundFormat formats from the value.
type ec2ParamKey[T any] struct {
	param          string
	field          func(T) string
	notFoundCode   string
	notFoundFormat string
}

// ec2DescribeSelected writes every resource each given list parameter names and the filters match, each item
// already wrapped by itemXML.
func ec2DescribeSelected[T any](w http.ResponseWriter, r *http.Request, list []T, keys []ec2ParamKey[T], matches func(T, map[string][]string) bool, itemXML func(T) string, action, set string) {
	wanted := make([][]string, len(keys))
	for i, k := range keys {
		wanted[i] = ec2ParamList(r, k.param)
		if k.notFoundCode == "" {
			continue
		}
		for _, value := range wanted[i] {
			if !slices.ContainsFunc(list, func(it T) bool { return k.field(it) == value }) {
				ec2ErrorXML(w, k.notFoundCode, fmt.Sprintf(k.notFoundFormat, value), http.StatusBadRequest)
				return
			}
		}
	}
	filters := ec2Filters(r)
	var items strings.Builder
next:
	for _, it := range list {
		for i, k := range keys {
			if len(wanted[i]) > 0 && !ec2StrInValues(k.field(it), wanted[i]) {
				continue next
			}
		}
		if matches(it, filters) {
			items.WriteString(itemXML(it))
		}
	}
	ec2WriteResponse(w, action, "<"+set+">"+items.String()+"</"+set+">")
}

// ec2MatchFieldFilters reports whether a resource passes every filter: a filter fields names matches that field's
// value against its values, and any other filter is a tag filter or ignored.
func ec2MatchFieldFilters(filters map[string][]string, fields map[string]string, tags []EC2Tag) bool {
	for name, vals := range filters {
		if field, ok := fields[name]; ok {
			if !ec2StrInValues(field, vals) {
				return false
			}
			continue
		}
		if handled, match := ec2TagFilterMatch(name, vals, tags); handled && !match {
			return false
		}
	}
	return true
}

// ec2Find reads one resource, refusing an ID no resource has with notFoundCode and the formatted message.
func ec2Find[T any](w http.ResponseWriter, store sim.Store[T], id, notFoundCode, notFoundFormat string) (T, bool) {
	item, ok := store.Get(id)
	if !ok {
		ec2ErrorXML(w, notFoundCode, fmt.Sprintf(notFoundFormat, id), http.StatusBadRequest)
	}
	return item, ok
}

// ec2FoundIfGiven refuses a request whose param names a resource that does not exist; an absent param passes.
func ec2FoundIfGiven[T any](w http.ResponseWriter, r *http.Request, param string, store sim.Store[T], notFoundCode, notFoundFormat string) bool {
	id := r.FormValue(param)
	if id == "" {
		return true
	}
	_, ok := ec2Find(w, store, id, notFoundCode, notFoundFormat)
	return ok
}

// ec2Modify stores the resource param names after edit changes it, and answers it inside elem. An edit that refuses
// the request writes the error and returns false.
func ec2Modify[T any](w http.ResponseWriter, r *http.Request, store sim.Store[T], param, notFoundCode, notFoundFormat string, edit func(*T) bool, fieldsXML func(T) string, action, elem string) {
	id := r.FormValue(param)
	it, ok := ec2Find(w, store, id, notFoundCode, notFoundFormat)
	if !ok || !edit(&it) {
		return
	}
	store.Put(id, it)
	ec2WriteResponse(w, action, "<"+elem+">"+fieldsXML(it)+"</"+elem+">")
}

// ec2SetIfGiven replaces *field with the request parameter when the request carries it.
func ec2SetIfGiven(r *http.Request, param string, field *string) {
	if v := r.FormValue(param); v != "" {
		*field = v
	}
}

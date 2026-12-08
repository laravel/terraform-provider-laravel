package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
)

// TestPathf checks the paths Pathf makes, and that it refuses every ID that
// isn't a single path segment.
func TestPathf(t *testing.T) {
	for _, tc := range []struct {
		name string
		path Path
		want string
	}{
		{"no ID", Pathf("/applications"), "/applications"},
		{"IDs", Pathf("/environments/%s/instances/%s", "env-1", "inst-1"), "/environments/env-1/instances/inst-1"},
		{"fixed query", Pathf("/environments/%s?include=application", "env-1"), "/environments/env-1?include=application"},
		{"added query", Pathf("/applications").withQuery("?filter[name]=web"), "/applications?filter[name]=web"},
		{"no added query", Pathf("/applications").withQuery(""), "/applications"},
	} {
		if tc.path.err != nil || tc.path.path != tc.want {
			t.Errorf("%s: got %q (err %v), want %q", tc.name, tc.path.path, tc.path.err, tc.want)
		}
	}

	for _, bad := range malformedIDs {
		p := Pathf("/applications/%s/environments", bad).withQuery("?page=2")
		if p.err == nil {
			t.Errorf("Pathf accepted the ID %q: %q", bad, p.path)
		}
	}
}

// malformedIDs are IDs that aren't one path segment, each of which would send
// a request to another route, or to none.
var malformedIDs = []string{"", ".", "..", "../x", "x/y", `x\y`, "x?y", "x#y", "x%2Fy", "x y", "x\ty"}

// notIDs lists the methods with a string argument that isn't an ID: Laravel
// Cloud gets it as a query value or in the body, escaped, never as a path
// segment.
var notIDs = map[string]string{
	"ListIPAddresses":     "region is a query value",
	"ListDatabasePresets": "the database type and region are query values",
	"SealSecretValue":     "the plaintext is sealed into a request body",
}

// TestEveryMethodRefusesMalformedIDs calls every Client method that takes a
// string with a malformed ID in each string argument, and checks that it
// fails without sending anything. A new method is covered without being added
// here, and one whose string argument isn't an ID has to say so in notIDs.
func TestEveryMethodRefusesMalformedIDs(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()

	c := NewClient("token", WithBaseURL(srv.URL+"/api"))
	v := reflect.ValueOf(c)
	ctxType := reflect.TypeFor[context.Context]()
	errType := reflect.TypeFor[error]()

	tested := 0
	for i := 0; i < v.NumMethod(); i++ {
		name := v.Type().Method(i).Name
		fn := v.Method(i)
		ft := fn.Type()
		var hasString bool
		for j := 0; j < ft.NumIn(); j++ {
			hasString = hasString || ft.In(j).Kind() == reflect.String
		}
		if !hasString || ft.NumOut() == 0 || ft.Out(ft.NumOut()-1) != errType {
			continue
		}
		if _, ok := notIDs[name]; ok {
			continue
		}
		tested++
		for _, bad := range malformedIDs {
			args := make([]reflect.Value, ft.NumIn())
			for j := range args {
				switch in := ft.In(j); {
				case in == ctxType:
					args[j] = reflect.ValueOf(context.Background())
				case in.Kind() == reflect.String:
					args[j] = reflect.ValueOf(bad).Convert(in)
				default:
					args[j] = reflect.Zero(in)
				}
			}
			before := requests.Load()
			out := fn.Call(args)
			if err := out[len(out)-1]; err.IsNil() {
				t.Errorf("%s(%q) returned no error", name, bad)
			}
			if requests.Load() != before {
				t.Errorf("%s(%q) sent a request", name, bad)
			}
		}
	}
	if tested < 50 {
		t.Fatalf("only %d methods were tested; the test is no longer finding them", tested)
	}
}

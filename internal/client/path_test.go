package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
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

// notIDs lists, by method, the positions of string arguments that aren't IDs
// (counting the context as 0): Laravel Cloud gets them as query values or in
// the body, escaped, never as path segments.
var notIDs = map[string]map[int]string{
	"ListIPAddresses":     {1: "region is a query value"},
	"ListDatabasePresets": {1: "the database type is a query value", 2: "region is a query value"},
	"SealSecretValue":     {1: "the plaintext is sealed into a request body"},
	"FindDomain":          {2: "the domain's name is a query value"},
	"SetPrimaryDomain":    {2: "the domain is sent in the request body"},
	"Do":                  {1: "the HTTP method"},
}

// TestEveryMethodRefusesMalformedIDs calls every Client method that takes a
// string with a malformed ID in one string argument at a time, the others
// valid, and checks that it fails naming that ID without sending anything.
// One at a time, so a check on one ID can't hide a missing check on another.
// A new method is covered without being added here, and one whose string
// argument isn't an ID has to say so in notIDs.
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
		for k := 0; k < ft.NumIn(); k++ {
			if ft.In(k).Kind() != reflect.String {
				continue
			}
			if _, notID := notIDs[name][k]; notID {
				continue
			}
			tested++
			for _, bad := range malformedIDs {
				args := make([]reflect.Value, ft.NumIn())
				for j := range args {
					switch in := ft.In(j); {
					case in == ctxType:
						args[j] = reflect.ValueOf(context.Background())
					case j == k:
						args[j] = reflect.ValueOf(bad).Convert(in)
					case in.Kind() == reflect.String:
						args[j] = reflect.ValueOf("id-1").Convert(in)
					default:
						args[j] = reflect.Zero(in)
					}
				}
				before := requests.Load()
				out := fn.Call(args)
				err, _ := out[len(out)-1].Interface().(error)
				switch {
				case err == nil:
					t.Errorf("%s with argument %d = %q returned no error", name, k, bad)
				case !strings.Contains(err.Error(), strconv.Quote(bad)):
					t.Errorf("%s with argument %d = %q: the error doesn't name it: %v", name, k, bad, err)
				}
				if requests.Load() != before {
					t.Errorf("%s with argument %d = %q sent a request", name, k, bad)
				}
			}
		}
	}
	if tested < 60 {
		t.Fatalf("only %d ID arguments were tested; the test is no longer finding them", tested)
	}
	t.Logf("%d ID arguments tested", tested)
}

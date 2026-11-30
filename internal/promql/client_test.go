// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package promql

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func server(t *testing.T, status int, resp string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/query" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		if r.URL.Query().Get("query") != `sum(up{job="x"})` {
			t.Errorf("query %q", r.URL.Query().Get("query"))
		}
		if tm := r.URL.Query().Get("time"); tm != "" && tm != strconv.FormatInt(at.Unix(), 10) { // Vector sends none: the server's clock
			t.Errorf("time %q", r.URL.Query().Get("time"))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(resp))
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL)
}

var at = time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)

const q = `sum(up{job="x"})`

func TestScalar(t *testing.T) {
	cases := []struct {
		name, resp string
		want       float64
		ok, err    bool
	}{
		{"vector", `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"42.5"]}]}}`, 42.5, true, false},
		{"scalar", `{"status":"success","data":{"resultType":"scalar","result":[1,"7"]}}`, 7, true, false},
		{"empty", `{"status":"success","data":{"resultType":"vector","result":[]}}`, 0, false, false},
		{"multi", `{"status":"success","data":{"resultType":"vector","result":[{"value":[1,"1"]},{"value":[1,"2"]}]}}`, 0, false, true},
		{"matrix", `{"status":"success","data":{"resultType":"matrix","result":[]}}`, 0, false, true},
		{"failure", `{"status":"error","errorType":"bad_data","error":"boom"}`, 0, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := server(t, 200, tc.resp)
			got, ok, err := c.Scalar(context.Background(), q, at)
			if (err != nil) != tc.err || ok != tc.ok || got != tc.want {
				t.Fatalf("got %v %v %v", got, ok, err)
			}
		})
	}
}

func TestScalar_HTTPErrors(t *testing.T) {
	c := server(t, 503, `down`)
	_, _, err := c.Scalar(context.Background(), q, at)
	if !IsUnavailable(err) {
		t.Fatalf("503: %v", err)
	}
	c = server(t, 404, `nope`)
	if _, _, err = c.Scalar(context.Background(), q, at); err == nil || IsUnavailable(err) {
		t.Fatalf("404: %v", err)
	}
}

func TestVector(t *testing.T) {
	resp := `{"status":"success","data":{"resultType":"vector","result":[
	  {"metric":{"tenant":"a","phase":"Ready"},"value":[1,"42.5"]},
	  {"metric":{},"value":[1,"NaN"]},
	  {"metric":{"tenant":"b"},"value":[1,"+Inf"]}]}}`
	c := server(t, 200, resp)
	got, err := c.Vector(context.Background(), q)
	if err != nil || len(got) != 3 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got[0].Labels["tenant"] != "a" || got[0].Labels["phase"] != "Ready" || got[0].Value != 42.5 {
		t.Errorf("sample 0 = %+v", got[0])
	}
	if got[1].Labels == nil || len(got[1].Labels) != 0 || got[1].Value == got[1].Value {
		t.Errorf("sample 1 = %+v, want NaN and empty labels", got[1])
	}
	if !math.IsInf(got[2].Value, 1) {
		t.Errorf("sample 2 = %+v, want +Inf", got[2])
	}
}

func TestVector_refusals(t *testing.T) {
	for name, resp := range map[string]string{
		"scalar":  `{"status":"success","data":{"resultType":"scalar","result":[1,"7"]}}`,
		"matrix":  `{"status":"success","data":{"resultType":"matrix","result":[]}}`,
		"failure": `{"status":"error","errorType":"bad_data","error":"boom"}`,
		"garbage": `{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"x"]}]}}`,
	} {
		if _, err := server(t, 200, resp).Vector(context.Background(), q); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	got, err := server(t, 200, `{"status":"success","data":{"resultType":"vector","result":[]}}`).Vector(context.Background(), q)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty vector: %v, %v", got, err)
	}
	if _, err := server(t, 503, `down`).Vector(context.Background(), q); !IsUnavailable(err) {
		t.Errorf("503: %v", err)
	}
	if _, err := server(t, 400, `bad`).Vector(context.Background(), q); err == nil || IsUnavailable(err) {
		t.Errorf("400: %v", err)
	}
}

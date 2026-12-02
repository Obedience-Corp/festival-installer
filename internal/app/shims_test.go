package app

import (
	"errors"
	"testing"
)

func TestClassifyShimsRun(t *testing.T) {
	exit1 := errors.New("exit status 1")
	cases := []struct {
		name string
		out  string
		err  error
		want shimsOutcome
	}{
		{"ok", `{"schema_version":1,"ok":true}`, nil, shimsSupported},
		{"ok with trailing newline", "{\"schema_version\":1,\"ok\":true}\n", nil, shimsSupported},
		{"supported but failed", `{"schema_version":1,"ok":false}`, exit1, shimsFailed},
		{"exit 0 but ok false", `{"schema_version":1,"ok":false}`, nil, shimsFailed},
		{"old obey exit 1 empty", "", exit1, shimsUnavailable},
		{"old obey exit 1 text", "obey wrap requires an interactive terminal", exit1, shimsUnavailable},
		{"exit 0 version text", "obey version 9.0.0", nil, shimsUnavailable},
		{"future schema", `{"schema_version":2,"ok":true}`, nil, shimsSchemaMismatch},
		{"json without schema", `{"ok":true}`, nil, shimsUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyShimsRun(tc.out, tc.err).Outcome; got != tc.want {
				t.Fatalf("outcome %v, want %v", got, tc.want)
			}
		})
	}
}

func TestClassifyShimsRunReadsTheStamp(t *testing.T) {
	exit1 := errors.New("exit status 1")
	stale := classifyShimsRun(`{"schema_version":1,"command":"check","ok":false,"stamp_current":false,"shims":[]}`, exit1)
	if stale.Outcome != shimsFailed || !stale.StampStale || stale.Detail != stampStaleMessage {
		t.Fatalf("stale stamp: %+v", stale)
	}
	other := classifyShimsRun(`{"schema_version":1,"command":"check","ok":false,"stamp_current":true}`, exit1)
	if other.Outcome != shimsFailed || other.StampStale {
		t.Fatalf("a stale shim with a current stamp: %+v", other)
	}
	older := classifyShimsRun(`{"schema_version":1,"ok":false}`, exit1)
	if older.StampStale {
		t.Fatalf("no stamp_current field read as stale: %+v", older)
	}
}

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Obedience-Corp/festival-installer/internal/app"
)

type fakeAcker struct {
	calls []app.WrapNoticeRequest
	ack   app.WrapNoticeAck
	err   error
}

func (f *fakeAcker) do(_ context.Context, req app.WrapNoticeRequest) (app.WrapNoticeAck, error) {
	f.calls = append(f.calls, req)
	return f.ack, f.err
}

func TestWrapNoticeTell(t *testing.T) {
	pending := &app.IntegrationReport{NewlyWrapped: []string{"claude"}, NewlyReordered: []string{"/h/.zshrc"}}
	rows := []struct {
		name        string
		interactive bool
		report      *app.IntegrationReport
		ack         app.WrapNoticeAck
		err         error
		wantCalls   int
		wantOut     string
		wantErr     string
	}{
		{"not interactive", false, pending, app.WrapNoticeAck{Notice: "text"}, nil, 0, "", ""},
		{"nil report", true, nil, app.WrapNoticeAck{Notice: "text"}, nil, 0, "", ""},
		{"disabled report", true, &app.IntegrationReport{Disabled: true, NewlyWrapped: []string{"claude"}}, app.WrapNoticeAck{Notice: "text"}, nil, 0, "", ""},
		{"nothing pending", true, &app.IntegrationReport{}, app.WrapNoticeAck{Notice: "text"}, nil, 0, "", ""},
		{"pending with a notice", true, pending, app.WrapNoticeAck{Notice: "text"}, nil, 1, "text\n", ""},
		{"pending but told by another caller", true, pending, app.WrapNoticeAck{}, nil, 1, "", ""},
		{"ack error", true, pending, app.WrapNoticeAck{Notice: "text"}, errors.New("boom"), 1, "", "wrap notice: boom\n"},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			f := &fakeAcker{ack: row.ack, err: row.err}
			var out, errOut bytes.Buffer
			tellWrapNotice(context.Background(), &out, &errOut, row.interactive, row.report, f.do)
			if len(f.calls) != row.wantCalls {
				t.Fatalf("ack calls = %d, want %d", len(f.calls), row.wantCalls)
			}
			if row.wantCalls == 1 && (!reflect.DeepEqual(f.calls[0].Providers, []string{"claude"}) || !reflect.DeepEqual(f.calls[0].Files, []string{"/h/.zshrc"})) {
				t.Errorf("request = %+v", f.calls[0])
			}
			if out.String() != row.wantOut {
				t.Errorf("stdout = %q, want %q", out.String(), row.wantOut)
			}
			if errOut.String() != row.wantErr {
				t.Errorf("stderr = %q, want %q", errOut.String(), row.wantErr)
			}
		})
	}
}

func TestWrapNoticeAllowed(t *testing.T) {
	rows := []struct {
		asJSON bool
		ci     string
		tty    bool
		want   bool
	}{
		{false, "", true, true},
		{true, "", true, false},
		{false, "1", true, false},
		{false, "", false, false},
	}
	for _, row := range rows {
		if got := wrapNoticeAllowed(row.asJSON, row.ci, row.tty); got != row.want {
			t.Errorf("wrapNoticeAllowed(%v, %q, %v) = %v", row.asJSON, row.ci, row.tty, got)
		}
	}
}

func TestWrapNoticeAckCommand(t *testing.T) {
	f := &fakeAcker{ack: app.WrapNoticeAck{Acknowledged: []string{"claude", "grok"}, Reordered: []string{"/h/a,b/.zshrc"}, Notice: "text"}}
	cmd := newWrapNoticeCommand(f.do)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"ack", "--provider", "claude", "--provider", "grok", "--file", "/h/a,b/.zshrc", "--json"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || !reflect.DeepEqual(f.calls[0].Providers, []string{"claude", "grok"}) || !reflect.DeepEqual(f.calls[0].Files, []string{"/h/a,b/.zshrc"}) {
		t.Fatalf("request = %+v", f.calls)
	}
	var env struct {
		OK   bool `json:"ok"`
		Data struct {
			Acknowledged []string `json:"acknowledged"`
			Notice       string   `json:"notice"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("not an envelope: %v\n%s", err, out.String())
	}
	if !env.OK || !reflect.DeepEqual(env.Data.Acknowledged, []string{"claude", "grok"}) || env.Data.Notice != "text" {
		t.Fatalf("envelope = %s", out.String())
	}
	if !strings.Contains(out.String(), `"reordered"`) || !strings.Contains(out.String(), `"disabled"`) {
		t.Fatalf("missing keys: %s", out.String())
	}
}

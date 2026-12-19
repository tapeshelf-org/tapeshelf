package notifytest

import (
	"errors"
	"reflect"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
)

func TestRecorder(t *testing.T) {
	r := &Recorder{Status: map[notify.Channel]notify.Status{notify.Email: notify.Failed}}
	m := notify.Message{Title: "T007 is full", Priority: notify.High}
	got, err := r.Send(t.Context(), m, notify.Ntfy, notify.Email)
	want := []notify.Result{{Channel: notify.Ntfy, Status: notify.Sent}, {Channel: notify.Email, Status: notify.Failed}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Send = %+v, %v, want %+v", got, err, want)
	}
	if got, want := r.Take(), []Message{{m, []notify.Channel{notify.Ntfy, notify.Email}}}; !reflect.DeepEqual(got, want) {
		t.Errorf("Take = %+v, want %+v", got, want)
	}
	r.Err = errors.New("disk")
	if got, err := r.Send(t.Context(), m, notify.Ntfy); got != nil || err != r.Err {
		t.Errorf("Send = %+v, %v, want only the error", got, err)
	}
	if got := r.Take(); got != nil {
		t.Errorf("Take = %+v, want nothing new", got)
	}
}

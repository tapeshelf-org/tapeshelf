package api

import (
	"net/http"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
)

// NotificationTest is the result of a test message in JSON.
type NotificationTest struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func toNotificationTest(r notify.Result) NotificationTest {
	return NotificationTest{OK: r.Status == notify.Sent, Detail: r.Detail}
}

func (a *API) testNotification(r *http.Request) (*response, error) {
	var body struct {
		Channel notify.Channel `json:"channel"`
	}
	if err := readBody(r, &body); err != nil {
		return nil, err
	}
	result, err := a.app.TestNotification(r.Context(), body.Channel)
	if err != nil {
		return nil, err
	}
	return ok(toNotificationTest(result))
}

package files

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/catalog"
	"github.com/tapeshelf-org/tapeshelf/internal/collection"
	"github.com/tapeshelf-org/tapeshelf/internal/collection/restoring"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
	"github.com/tapeshelf-org/tapeshelf/internal/library"
	"github.com/tapeshelf-org/tapeshelf/internal/web/copy"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
	"github.com/tapeshelf-org/tapeshelf/test/golden"
)

func onTape(number string, is library.Condition, files int64) collection.OnTapes {
	return collection.OnTapes{Tape: library.Tape{ID: number, Name: "Games Vol. 1", Condition: is, Place: "home"}, Amount: catalog.Amount{Files: files, Bytes: files * 1e9}}
}

// The plan asks before anything is read from a damaged tape. With nothing else to restore, that is the only button.
func TestPlanWithADamagedTape(t *testing.T) {
	good, bad := onTape("T003", library.OK, 5), onTape("T004", library.Damaged, 2)
	rest := collection.Rest{Amount: bad.Amount, Tapes: []collection.OnTapes{bad}}
	ask := request{}
	for name, d := range map[string]planData{
		"restore-plan-damaged":        {ask: ask, damaged: true, plan: &restoring.Plan{Amount: bad.Amount, Rest: rest, Tapes: rest.Tapes, Takes: time.Hour}},
		"restore-plan-partly-damaged": {ask: ask, plan: &restoring.Plan{Amount: good.Amount, Rest: rest, Tapes: []collection.OnTapes{good}, Takes: time.Hour, Missing: 3, MissingRest: 2}},
	} {
		t.Run(name, func(t *testing.T) { golden.Check(t, name, RestorePlan(newPlan(d, golden.Now))) })
	}

	// It is read in another way without an end of data, and the page says so.
	rest.Tapes[0].Tape.NoEndAt = &golden.Now
	if vm := newPlan(planData{ask: ask, damaged: true, plan: &restoring.Plan{Amount: bad.Amount, Rest: rest, Tapes: rest.Tapes}}, golden.Now); vm.Damaged.Means != "T004 has no end of data after a power cut, so tapeshelf reads it without LTFS. "+copy.RestoreDamagedMeans {
		t.Errorf("without an end of data, the page says %q", vm.Damaged.Means)
	}

	// A drive that cannot read the tape at all is no reason to ask.
	never := newPlan(planData{ask: ask, damaged: true, plan: &restoring.Plan{Amount: bad.Amount, Rest: rest, Tapes: rest.Tapes, CannotRead: []string{"T004"}}}, golden.Now)
	if never.Damaged != nil || never.Never == "" {
		t.Errorf("the plan of a tape that no drive reads asks %+v", never.Damaged)
	}
	// Of a snapshot, the files on the damaged tape are in OnNoTape too. Only the others are nowhere.
	past := newPlan(planData{ask: ask, plan: &restoring.Plan{Amount: good.Amount, Rest: rest, Tapes: []collection.OnTapes{good}, AsOf: new(golden.Now), OnNoTape: 3}}, golden.Now)
	if past.Damaged == nil || past.Missing != copy.RestoreOnNoTape("1", true) {
		t.Errorf("the plan of a snapshot says %q and asks %+v", past.Missing, past.Damaged)
	}
}

// Somebody marks the tape while the page is open. The button for tapes that count does not read it, and the page
// does not talk about fields of the API.
func TestMarkedWhileThePageIsOpen(t *testing.T) {
	a := newRecorder(fixture.Everyday)
	f := fault.New(fault.Conflict, "Only T004 has what is selected. Say so with allow_damaged_tapes.")
	f.Details = map[string]any{"tapes": []string{"T004"}}
	a.err = f
	r := httptest.NewRequest("POST", routes.QueueJob(), strings.NewReader("file=1&to=/storage"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("HX-Request", "true")
	body := a.serve(r).Body.String()
	if !strings.Contains(body, copy.RestoreDamagedNow("T004", true)) || strings.Contains(body, "allow_damaged_tapes") {
		t.Errorf("the answer is %s", body)
	}
	if strings.Contains(string(a.queued[0].Params), "allow_damaged_tapes") {
		t.Errorf("without the question, the job gets %s", a.queued[0].Params)
	}
}

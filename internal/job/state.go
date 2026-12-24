package job

import "slices"

// State is the state of a job, as in the API.
type State string

const (
	// Scheduled waits for its time, then it joins the end of the queue.
	Scheduled State = "scheduled"
	// Queued waits for a drive. A job that was resumed may hold its drive already.
	Queued State = "queued"
	// Running means that a worker calls the kind of the job. Outside a worker it
	// exists only between the end of the process and the next Engine.Start.
	Running State = "running"
	// Pausing runs on until the step reaches a place where it can pause.
	Pausing State = "pausing"
	// Waiting needs something, see Wait. The job holds its drive until the user
	// skips it.
	Waiting State = "waiting"
	// Paused goes on when the user resumes it. It holds its drive until the user
	// skips it, so that nothing else starts and its tape stays in the drive.
	Paused State = "paused"
	// Stopped has a problem and goes on when the user has answered it. It does not
	// hold a drive.
	Stopped State = "stopped"

	// These three are final.
	Done      State = "done"
	Cancelled State = "cancelled"
	Failed    State = "failed"
)

// transitions lists, for every state, the states that can follow it. Every
// change of a state goes through change.to, which checks this table.
var transitions = map[State][]State{
	Scheduled: {
		Queued,    // its time has come, or the user runs it now
		Cancelled, // by the user
	},
	Queued: {
		Running,   // a free drive takes it
		Cancelled, // by the user
	},
	Running: {
		Pausing,   // the user asks for a pause
		Waiting,   // the step needs something; or the process ended while it ran
		Stopped,   // the step met a problem
		Done,      // the last step has ended
		Cancelled, // by the user, once the step has returned
		Failed,    // the step returned an error
	},
	Pausing: {
		Running,   // the user resumes it before it has paused
		Paused,    // the step has ended or paused; or the process ended
		Stopped,   // as from Running
		Done,      //
		Cancelled, //
		Failed,    //
	},
	Waiting: {
		Running,   // what it needs is there
		Queued,    // it gives the drive to a skipped job whose tape was inserted, or needs another one
		Paused,    // by the user
		Cancelled, // by the user
	},
	Paused: {
		Queued,    // the user resumes it
		Cancelled, // by the user
	},
	Stopped: {
		Queued,    // the problem was answered
		Cancelled, // by the user
	},
	Done:      {},
	Cancelled: {},
	Failed:    {},
}

// States returns all states.
func States() []State {
	return []State{Scheduled, Queued, Running, Pausing, Waiting, Paused, Stopped, Done, Cancelled, Failed}
}

// Finished reports whether the state is final.
func (s State) Finished() bool { return s == Done || s == Cancelled || s == Failed }

// NotEnded are the states of a job that still needs something or does something: all but the final
// ones. Pages and the application ask for such jobs with it.
var NotEnded = slices.DeleteFunc(States(), State.Finished)

func (s State) canBecome(next State) bool { return slices.Contains(transitions[s], next) }

// StepState is the state of one step of a job.
type StepState string

const (
	StepPending StepState = "pending"
	// StepRunning has begun and is not over, also while its job waits or is
	// paused.
	StepRunning   StepState = "running"
	StepDone      StepState = "done"
	StepCancelled StepState = "cancelled"
	StepFailed    StepState = "failed"
)

// ending says how a call of Kind.Step or Kind.Resume ended.
type ending int

const (
	noEnding ending = iota
	ended           // the step is over
	goesOn          // only Resume: call Step now
	waits
	paused
	stopped
	failed // with an error
)

// after decides what follows when a call of the kind has ended and the user may
// have acted in the meantime. now is Running or Pausing, cancelling says whether
// the user has cancelled the job, and last whether no step is left.
//
//   - A job that has finished its last step is done. A request to cancel or pause
//     it came too late: nothing is left that could be prevented.
//   - Otherwise cancelling wins over everything, also over an error.
//   - A failure and a problem win over pausing, because the user must know them.
//   - Pausing wins over waiting and over the next step.
func after(now State, cancelling bool, how ending, last bool) (State, StepState) {
	step := StepRunning
	if how == ended {
		step = StepDone
	}
	switch {
	case how == ended && last:
		return Done, step
	case cancelling && how == ended:
		return Cancelled, step
	case cancelling:
		return Cancelled, StepCancelled
	case how == failed:
		return Failed, StepFailed
	case how == stopped:
		return Stopped, step
	case now == Pausing:
		return Paused, step
	case how == waits:
		return Waiting, step
	default:
		// The next step, the same one after Resume, or the same one again because
		// the user has taken back the pause that it answers.
		return Running, step
	}
}

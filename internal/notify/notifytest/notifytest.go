// Package notifytest has a notify.Sender for tests, which sends nothing.
package notifytest

import (
	"context"
	"slices"
	"sync"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
)

// Recorder remembers the messages. The zero value accepts all of them. It is safe
// for concurrent use.
type Recorder struct {
	// Status is the result for some channels, such as notify.Failed. The others
	// get notify.Sent. Do not change it while something sends.
	Status map[notify.Channel]notify.Status
	// Err is returned instead of any result, as if the settings could not be read.
	Err error

	mu       sync.Mutex
	messages []Message
}

// Message is a message with the channels that it was for.
type Message struct {
	notify.Message
	To []notify.Channel
}

var _ notify.Sender = (*Recorder)(nil)

// Send implements notify.Sender.
func (r *Recorder) Send(ctx context.Context, m notify.Message, to ...notify.Channel) ([]notify.Result, error) {
	if r.Err != nil {
		return nil, r.Err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, Message{m, slices.Clone(to)})
	results := make([]notify.Result, len(to))
	for i, channel := range to {
		results[i] = notify.Result{Channel: channel, Status: notify.Sent}
		if status, ok := r.Status[channel]; ok {
			results[i].Status = status
		}
	}
	return results, nil
}

// Take returns the messages since the last call, the oldest first, also those for
// a channel that fails.
func (r *Recorder) Take() []Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	taken := r.messages
	r.messages = nil
	return taken
}

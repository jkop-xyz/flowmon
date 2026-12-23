package httpserver

import (
	"context"
	"net/http"
	"time"
)

// lastWrite is how long a request that ends because Flowmon stops may go on writing: enough
// for a last answer, or the rest of a small backup, to a client that reads.
const lastWrite = 2 * time.Second

// untilStopping returns r's context, which also ends when Flowmon begins to stop. Shutdown
// waits for every open request and ends none, so one that lasts as long as its client likes
// has to end itself. done must be called before the handler returns.
func (o Options) untilStopping(w http.ResponseWriter, r *http.Request) (ctx context.Context, done func()) {
	ctx, cancel := context.WithCancel(r.Context())
	if o.Stopping == nil {
		return ctx, cancel
	}
	ended := make(chan struct{})
	stop := context.AfterFunc(o.Stopping, func() {
		defer close(ended)
		cancel()
		// Writing to a client that doesn't read would wait for as long as it likes.
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(lastWrite))
	})
	return ctx, func() {
		if !stop() {
			<-ended // the ResponseWriter is no longer valid once the handler returned
		}
		cancel()
	}
}

// stopping says whether Flowmon has begun to stop.
func (o Options) stopping() bool { return o.Stopping != nil && o.Stopping.Err() != nil }

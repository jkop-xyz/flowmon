package httpserver

import (
	"net/http"
	"sync"
	"testing"
)

func TestSimultaneousWrongCodesStayWithinTheLimit(t *testing.T) {
	s := newUsersServer(t)
	ann := s.withTwoFactor("ann", "viewer")
	_, ch, _ := ann.password()
	var (
		mu    sync.Mutex
		codes = map[int]int{}
		wg    sync.WaitGroup
		start = make(chan struct{})
	)
	for range 20 {
		wg.Go(func() {
			b := &client{t: t, h: s.h}
			<-start
			w := b.do("POST", "/api/auth/login/2fa", `{"challenge":"`+ch+`","code":"000000"}`)
			mu.Lock()
			codes[w.Code]++
			mu.Unlock()
		})
	}
	close(start)
	wg.Wait()
	if codes[http.StatusForbidden] > 5 {
		t.Errorf("20 wrong codes at once: %v, want at most 5 checked", codes)
	}
}

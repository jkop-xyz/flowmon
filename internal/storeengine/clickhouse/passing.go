package clickhouse

import (
	"errors"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/proto"
)

// passingCodes are the errors a server answers with while it is restarting, overloaded or
// short of something it can get back: the same statement can work later. The value says
// whether the server refuses before it stores anything; the others can come after a part of
// an insert was stored.
var passingCodes = map[int32]bool{
	159: false, // TIMEOUT_EXCEEDED
	173: false, // CANNOT_ALLOCATE_MEMORY
	202: true,  // TOO_MANY_SIMULTANEOUS_QUERIES
	203: true,  // NO_FREE_CONNECTION
	209: false, // SOCKET_TIMEOUT
	210: false, // NETWORK_ERROR
	236: false, // ABORTED, which a server that is shutting down answers
	241: false, // MEMORY_LIMIT_EXCEEDED
	242: true,  // TABLE_IS_READ_ONLY
	243: true,  // NOT_ENOUGH_SPACE
	252: true,  // TOO_MANY_PARTS
	319: false, // UNKNOWN_STATUS_OF_INSERT
	394: false, // QUERY_WAS_CANCELLED
	439: true,  // CANNOT_SCHEDULE_TASK
	745: true,  // SERVER_OVERLOADED
	999: false, // KEEPER_EXCEPTION
}

// Passing says whether an insert that failed with err can work later. It can when the
// server didn't answer (it is unreachable, the connection broke, a time limit ran out) and
// when it answered with one of passingCodes. Any other answer is the server's final word:
// a missing right, a wrong login, a table that isn't what Flowmon expects. untouched says
// that such an insert certainly stored nothing.
func Passing(err error) (passing, untouched bool) {
	var ex *ch.Exception
	if errors.As(err, &ex) {
		untouched, passing = passingCodes[ex.Code]
		return passing, untouched
	}
	// What the client itself found wrong with the rows.
	var bad *proto.BlockError
	if err == nil || errors.As(err, &bad) || errors.Is(err, ch.ErrBatchInvalid) {
		return false, false
	}
	return true, false
}

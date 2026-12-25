package probe

import "io"

func init() {
	latencyWrapLog = func(sink io.Writer) (io.Writer, func()) {
		server := &Server{}
		return server.queueLog(sink), func() { _ = server.logQueues[0].Close(logFlushTimeout) }
	}
}

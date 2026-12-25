package probe

import (
	"fmt"
	"time"
)

const (
	tcpWriteTimeout = 10 * time.Second
	// Room events are a few hundred bytes. A client this far behind has not
	// read anything for minutes.
	tcpPushBacklogBytes = 1 << 20
)

// queuedPush is a server-initiated packet waiting for one recipient.
type queuedPush struct {
	data   []byte
	result string
}

// pushTCP sends a packet that another player's action or a timer caused. It
// never waits for the recipient: a hung client keeps its connection open with
// a full socket buffer, and waiting for it would hold up the acting player and
// every recipient after it. Packets for one recipient stay in order, including
// relative to replies sent through writeTCP.
func (server *Server) pushTCP(session *connectionSession, data []byte, result string) {
	if session == nil || session.connection == nil {
		return
	}
	session.pushMu.Lock()
	if session.pushBytes+len(data) > tcpPushBacklogBytes {
		session.pushes, session.pushBytes = nil, 0
		session.pushMu.Unlock()
		server.log(logEvent{Level: "warn", Event: "tcp_client_stalled", ConnectionID: session.connectionID, AccountID: fmt.Sprint(session.liveUIN.Load()), Result: "connection_closed", Network: "tcp", LocalAddress: session.localAddress, RemoteAddress: session.remoteAddress})
		_ = session.connection.Close()
		return
	}
	session.pushes = append(session.pushes, queuedPush{data: data, result: result})
	session.pushBytes += len(data)
	start := !session.pushing
	session.pushing = true
	session.pushMu.Unlock()
	if start && !server.runBackground(func() { server.drainPushes(session) }) {
		session.pushMu.Lock()
		session.pushing = false
		session.pushMu.Unlock()
	}
}

func (server *Server) drainPushes(session *connectionSession) {
	for {
		session.sendMu.Lock()
		written := server.writePushesLocked(session)
		session.sendMu.Unlock()
		session.pushMu.Lock()
		if !written || len(session.pushes) == 0 {
			session.pushing = false
			session.pushMu.Unlock()
			return
		}
		session.pushMu.Unlock()
	}
}

// writePushesLocked writes everything queued so far. The caller holds sendMu.
func (server *Server) writePushesLocked(session *connectionSession) bool {
	session.pushMu.Lock()
	pushes := session.pushes
	session.pushes, session.pushBytes = nil, 0
	session.pushMu.Unlock()
	for _, push := range pushes {
		if !server.writeTCPFrame(session.connection, session.connectionID, session.localAddress, session.remoteAddress, push.data, push.result) {
			return false
		}
	}
	return true
}

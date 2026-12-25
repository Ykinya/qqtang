package probe

import (
	"bytes"
	"fmt"
	"net"
	"time"

	"qqtang/internal/protocol/directory"
	"qqtang/internal/protocol/game"
)

// hostLoopbackIP is where the hosting player's own game connects when friends
// use a public address. Going through that public address would need a router
// that loops both TCP and UDP back into the house, and many loop only TCP: the
// host can then log in but neither sees nor is seen by anyone. 127.0.0.1 is not
// usable for this purpose because tunnel programs deliver remote players there.
var hostLoopbackIP = net.IPv4(127, 0, 0, 2).To4()

// buildHostHallPayload is the district directory for that one player.
func buildHostHallPayload(config DirectoryHallConfig) ([]byte, error) {
	config.ServerIP = hostLoopbackIP.String()
	if config.ShopServerIP != "" {
		config.ShopServerIP = config.ServerIP
	}
	if config.DealServerIP != "" {
		config.DealServerIP = config.ServerIP
	}
	native, err := config.NativeConfig()
	if err != nil {
		return nil, err
	}
	return directory.BuildLocalHallPayload(native)
}

func (server *Server) hallPayloadFor(session *connectionSession) []byte {
	if session != nil && len(server.hostHallPayload) != 0 && hostLoopbackIP.Equal(net.ParseIP(remoteHost(session.localAddress))) {
		return server.hostHallPayload
	}
	return server.directoryHallPayload
}

// listenHostUDP opens the host's address beside a wildcard listener. Replies
// must come from the address the client was told about, and a wildcard socket
// would answer loopback traffic from 127.0.0.1. Windows allows the more specific
// binding; elsewhere it fails and the host uses the ordinary address.
func listenHostUDP(wildcard *net.UDPConn) *net.UDPConn {
	address, ok := wildcard.LocalAddr().(*net.UDPAddr)
	if !ok || !address.IP.IsUnspecified() {
		return nil
	}
	connection, err := net.ListenUDP("udp4", &net.UDPAddr{IP: hostLoopbackIP, Port: address.Port})
	if err != nil {
		return nil
	}
	_ = connection.SetReadBuffer(udpSocketBufferBytes)
	_ = connection.SetWriteBuffer(udpSocketBufferBytes)
	return connection
}

// advertisedUDPAddress is the server address known to a client that uses this
// listener.
func (server *Server) advertisedUDPAddress(connection *net.UDPConn) net.IP {
	if local, ok := connection.LocalAddr().(*net.UDPAddr); ok && hostLoopbackIP.Equal(local.IP) {
		return hostLoopbackIP
	}
	if address := net.ParseIP(server.config.NetworkSettings.ServerIP).To4(); address != nil {
		return address
	}
	// A DNS name was resolved while loading the configuration.
	if server.config.DirectoryHall != nil {
		return net.ParseIP(server.config.DirectoryHall.ServerIP).To4()
	}
	return nil
}

// sameClientHost compares the source of a datagram with that of the TCP
// session. One local program may appear as different loopback addresses.
func sameClientHost(left, right string) bool {
	if left == right {
		return true
	}
	leftIP, rightIP := net.ParseIP(left), net.ParseIP(right)
	return leftIP != nil && rightIP != nil && leftIP.IsLoopback() && rightIP.IsLoopback()
}

// plausibleClientHost decides whether a datagram may come from the player who
// owns a TCP session. Normally both have the same source address.
//
// Some home routers forward a UDP port by rewriting the source to their own
// private address while they leave forwarded TCP alone. Every datagram of an
// internet player then arrives from the gateway, and insisting on the public
// address would silence that player for good. A private source cannot be
// received from the internet without such a router, so everyone who reaches this
// socket directly is still held to the address of the TCP session. The player's
// UIN and room identity must match a live login in every case.
func plausibleClientHost(tcpHost, udpHost string) bool {
	return sameClientHost(tcpHost, udpHost) || maskedByRouter(tcpHost, udpHost)
}

func maskedByRouter(tcpHost, udpHost string) bool {
	tcpIP, udpIP := net.ParseIP(tcpHost), net.ParseIP(udpHost)
	return tcpIP != nil && udpIP != nil && udpIP.IsPrivate() && !tcpIP.IsPrivate() && !tcpIP.IsLoopback()
}

// maskedSourceHold is how long a working endpoint is protected when the source
// address no longer identifies its owner. Clients are never silent this long
// during a match, and a restarted client keeps trying.
const maskedSourceHold = 3 * time.Second

// maskedSourceConflicts keeps a datagram whose origin the router has hidden from
// taking over a player who is still sending from another endpoint.
func maskedSourceConflicts(session *connectionSession, presence roomPeerUDPEndpoint, remote *net.UDPAddr, now time.Time) bool {
	if session == nil || presence.Address == nil || !maskedByRouter(remoteHost(session.remoteAddress), remote.IP.String()) {
		return false
	}
	return (!presence.Address.IP.Equal(remote.IP) || presence.Address.Port != remote.Port) && now.Sub(presence.lastSeen) < maskedSourceHold
}

// sharedEndpointLocked finds another player registered at the same address and
// port. Answers to that address reach only one of them, whoever the router
// picks, which no server can correct.
func (server *Server) sharedEndpointLocked(uin uint32, remote *net.UDPAddr) uint32 {
	for other, presence := range server.roomPeerUDPPresence {
		if other != uin && presence.Address != nil && presence.Address.IP.Equal(remote.IP) && presence.Address.Port == remote.Port {
			return other
		}
	}
	return 0
}

func (server *Server) logSharedEndpoint(uin, other uint32, remote *net.UDPAddr) {
	server.log(logEvent{
		Level: "warn", Event: "udp_endpoint_shared", AccountID: fmt.Sprint(uin), Result: fmt.Sprintf("with_%d", other),
		ErrorContext: "the router merged two players into one UDP address", Network: "udp", RemoteAddress: remote.String(),
	})
}

// withholdDirectPath keeps players who are not on one local network on the
// server relay.
//
// A client moves its gameplay stream to a direct path as soon as the peer
// confirms, through this message, that one probe arrived. It never moves back.
// Behind home routers that path often works for a minute and then closes, because
// nothing keeps the other side's mapping open. From then on every movement and
// explosion for that peer is lost while both sides look connected. Without the
// confirmation the client keeps sending through the server, as it always does
// for peers it cannot reach. Only confirmations carry a non-zero first byte; the
// message that starts the negotiation still passes.
func (server *Server) withholdDirectPath(sender *connectionSession, request game.TransferUDPOKRequest) bool {
	if len(request.Info) == 0 || request.Info[0] == game.TransferUDPOKStartNegotiationMode {
		return false
	}
	server.liveMu.RLock()
	defer server.liveMu.RUnlock()
	for _, live := range server.liveSessions {
		if live.liveUIN.Load() == request.DestinationUIN {
			return !shareLocalNetwork(remoteHost(sender.remoteAddress), remoteHost(live.remoteAddress))
		}
	}
	return true
}

func shareLocalNetwork(left, right string) bool {
	leftIP, rightIP := net.ParseIP(left), net.ParseIP(right)
	if leftIP == nil || rightIP == nil {
		return left == right
	}
	return leftIP.IsLoopback() && rightIP.IsLoopback() || leftIP.IsPrivate() && rightIP.IsPrivate()
}

// udpCheckRequest starts a connectivity test sent by the launch scripts. The
// answer has the same length, so it cannot amplify traffic, and it reveals only
// the sender's own address.
var (
	udpCheckRequest  = []byte("QQT-UDP-CHECK?")
	udpCheckResponse = []byte("QQT-UDP-CHECK!")
)

const udpCheckLength = 32 // marker, 4 bytes sequence, 4 bytes IPv4, 2 bytes port, padding

func answerUDPCheck(connection *net.UDPConn, remote *net.UDPAddr, data []byte) bool {
	if len(data) != udpCheckLength || !bytes.HasPrefix(data, udpCheckRequest) {
		return false
	}
	answer := append([]byte(nil), data...)
	offset := copy(answer, udpCheckResponse) + 4
	if ipv4 := remote.IP.To4(); ipv4 != nil {
		copy(answer[offset:], ipv4)
		answer[offset+4], answer[offset+5] = byte(remote.Port>>8), byte(remote.Port)
	}
	_, _ = connection.WriteToUDP(answer, remote)
	return true
}

func roomPeerKeepaliveDatagram(data []byte) bool {
	return len(data) == game.LegacyUDPControlHeaderSize && isLegacyUDPControlDatagram(data)
}

// handleLegacyUDPKeepalive keeps the endpoint of a silent player current, for
// example while everybody waits in a room.
func (server *Server) handleLegacyUDPKeepalive(connection *net.UDPConn, local string, remote *net.UDPAddr, header game.LegacyUDPControlHeader) {
	session, err := server.validateLegacyUDPSender(header, remote)
	if err != nil {
		return
	}
	observed, err := observedLegacyUDPEndpoint(remote)
	if err != nil {
		return
	}
	server.roomPeerUDPMu.Lock()
	defer server.roomPeerUDPMu.Unlock()
	presence, found := server.roomPeerUDPPresence[header.UIN]
	if !found || presence.PlayerID != header.PlayerID {
		return
	}
	if !sameLegacyUDPEndpoint(presence.Address, observed) && maskedSourceConflicts(session, presence, remote, time.Now()) {
		return
	}
	if !sameLegacyUDPEndpoint(presence.Address, observed) &&
		server.moveRoomPeerPresenceLocked(&presence, uint16(session.liveRoomID.Load()), header, connection, remote) != nil {
		return
	}
	server.noteUplinkPacketLocked(&presence, header, time.Now())
	server.roomPeerUDPPresence[header.UIN] = presence
}

// roomPeerUplinkQuality counts datagrams that never arrived from one client.
// The client numbers everything it sends from its gameplay socket.
type roomPeerUplinkQuality struct {
	since          time.Time
	received, lost uint32
}

const (
	uplinkQualityWindow = 10 * time.Second
	// A larger jump is a restarted counter, not loss.
	uplinkMaximumGap = 1000
)

func (server *Server) noteUplinkPacketLocked(presence *roomPeerUDPEndpoint, header game.LegacyUDPControlHeader, now time.Time) {
	presence.lastSeen = now
	quality := &presence.uplink
	quality.received++
	if !presence.multicastSeen {
		presence.multicastSeen, presence.multicastNumber = true, header.PacketNumber
	} else if legacyUDPSequenceAfter(header.PacketNumber, presence.multicastNumber) {
		if gap := header.PacketNumber - presence.multicastNumber - 1; gap <= uplinkMaximumGap {
			quality.lost += gap
		}
		presence.multicastNumber = header.PacketNumber
	} else if quality.lost > 0 {
		quality.lost-- // it was late, not lost
	}
	if elapsed := now.Sub(quality.since); elapsed >= uplinkQualityWindow {
		if !quality.since.IsZero() && quality.received > 20 {
			server.log(logEvent{
				Level: "info", Event: "udp_uplink_quality", AccountID: fmt.Sprint(header.UIN), Network: "udp",
				Result: fmt.Sprintf("received_%d_lost_%d", quality.received, quality.lost),
			})
		}
		*quality = roomPeerUplinkQuality{since: now}
	}
}

// matchUDPStatusDelay leaves a client time for several registration attempts.
const matchUDPStatusDelay = 5 * time.Second

// scheduleMatchUDPStatus records which players of a match can exchange
// movement. Without a registration a client discards its own gameplay datagrams
// silently, so the log would otherwise contain no trace of the problem.
func (server *Server) scheduleMatchUDPStatus(roomID uint16) {
	if server.done == nil {
		return
	}
	server.runAfter(matchUDPStatusDelay, func() {
		for _, session := range server.liveRoomRoutingSessions(roomID) {
			uin := session.liveUIN.Load()
			server.roomPeerUDPMu.Lock()
			presence, registered := server.roomPeerUDPPresence[uin]
			server.roomPeerUDPMu.Unlock()
			event := logEvent{
				Level: "info", Event: "match_udp_status", AccountID: fmt.Sprint(uin), RoomID: fmt.Sprint(roomID),
				Result: "registered", RemoteAddress: session.remoteAddress,
			}
			if !registered {
				event.Level, event.Result = "warn", "missing"
				event.ErrorContext = "no UDP registration arrived; this player neither sees nor is seen by others"
			} else if presence.Address != nil {
				event.LocalAddress = presence.Address.String()
			}
			server.log(event)
		}
	})
}

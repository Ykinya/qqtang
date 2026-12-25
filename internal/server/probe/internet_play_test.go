package probe

import (
	"bytes"
	"context"
	"io"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"

	"qqtang/internal/protocol/capture"
	"qqtang/internal/protocol/game"
)

func TestDirectPathIsWithheldOutsideOneLocalNetwork(t *testing.T) {
	server, actor, peer := newRoomPeerUDPTestServer(t)
	confirm := game.TransferUDPOKRequest{SourceUIN: actor.UIN, DestinationUIN: peer.UIN, DestinationPlayerID: 2, Info: []byte{1, 203, 0, 113, 9, 0x9c, 0x40}}
	start := confirm
	start.Info = []byte{game.TransferUDPOKStartNegotiationMode}
	for _, test := range []struct {
		actor, peer string
		withheld    bool
	}{
		{"192.168.1.5:1000", "192.168.1.6:1000", false},
		{"127.0.0.1:1000", "127.0.0.1:1001", false},
		{"127.0.0.1:1000", "203.0.113.9:1000", true},
		{"192.168.1.5:1000", "203.0.113.9:1000", true},
		{"198.51.100.7:1000", "203.0.113.9:1000", true},
		{"26.1.2.3:1000", "26.4.5.6:1000", true},
	} {
		actor.remoteAddress, peer.remoteAddress = test.actor, test.peer
		if got := server.withholdDirectPath(actor, confirm); got != test.withheld {
			t.Errorf("confirmation %s -> %s withheld = %t, want %t", test.actor, test.peer, got, test.withheld)
		}
		if server.withholdDirectPath(actor, start) {
			t.Errorf("negotiation start %s -> %s was withheld", test.actor, test.peer)
		}
	}
}

func TestUDPCheckAnswersOnlyItsOwnRequest(t *testing.T) {
	server, client := listenRoomPeerUDPTest(t), listenRoomPeerUDPTest(t)
	defer server.Close()
	defer client.Close()
	remote := client.LocalAddr().(*net.UDPAddr)
	request := make([]byte, udpCheckLength)
	copy(request, udpCheckRequest)
	copy(request[len(udpCheckRequest):], []byte{1, 2, 3, 4})
	if answerUDPCheck(server, remote, request[:20]) || answerUDPCheck(server, remote, make([]byte, udpCheckLength)) {
		t.Fatal("unrelated datagram was treated as a check")
	}
	if !answerUDPCheck(server, remote, request) {
		t.Fatal("check was ignored")
	}
	answer := make([]byte, 100)
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := client.ReadFromUDP(answer)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte("QQT-UDP-CHECK!"), 1, 2, 3, 4, 127, 0, 0, 1), byte(remote.Port>>8), byte(remote.Port))
	if n != udpCheckLength || !bytes.HasPrefix(answer[:n], want) {
		t.Fatalf("answer = %x, want prefix %x and length %d", answer[:n], want, udpCheckLength)
	}
}

func TestKeepaliveFollowsPortAndCountsLoss(t *testing.T) {
	server, actor, peer := newRoomPeerUDPTestServer(t)
	var log bytes.Buffer
	server.logWriter = &log
	serverSocket, first, second, peerSocket := listenRoomPeerUDPTest(t), listenRoomPeerUDPTest(t), listenRoomPeerUDPTest(t), listenRoomPeerUDPTest(t)
	hostSocket := listenRoomPeerUDPTest(t)
	for _, socket := range []*net.UDPConn{serverSocket, first, second, peerSocket, hostSocket} {
		defer socket.Close()
	}
	deliver := func(listener, from *net.UDPConn, header game.LegacyUDPControlHeader, presence *game.LegacyUDPEndpoint, multicast *game.LegacyUDPMulticastPayload) {
		t.Helper()
		data, err := (game.LegacyUDPControlPacket{Header: header, Presence: presence, Multicast: multicast}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		if !server.handleLegacyUDPControl(listener, "game-udp", "test", "", from.LocalAddr().(*net.UDPAddr), data) {
			t.Fatalf("type %d was not handled", header.Type)
		}
	}
	header := func(session *connectionSession, kind game.LegacyUDPMessageType, number uint32) game.LegacyUDPControlHeader {
		return game.LegacyUDPControlHeader{PlayerID: session.Profile.PlayerID, UIN: session.UIN, Type: kind, PacketNumber: number}
	}
	endpoint := &game.LegacyUDPEndpoint{IPv4: [4]byte{127, 0, 0, 1}, Port: 1}
	deliver(serverSocket, first, header(actor, game.LegacyUDPPresenceType, 1), endpoint, nil)
	// The peer registered through another listener, as the host does.
	deliver(hostSocket, peerSocket, header(peer, game.LegacyUDPPresenceType, 1), endpoint, nil)

	deliver(serverSocket, first, header(actor, game.LegacyUDPKeepaliveType, 2), nil, nil)
	deliver(serverSocket, second, header(actor, game.LegacyUDPKeepaliveType, 3), nil, nil)
	if got := server.roomPeerUDPPresence[actor.UIN].Address.Port; got != second.LocalAddr().(*net.UDPAddr).Port {
		t.Fatal("keepalive from a new port did not move the endpoint")
	}
	server.roomPeerUDPMu.Lock()
	presence := server.roomPeerUDPPresence[actor.UIN]
	presence.uplink = roomPeerUplinkQuality{since: time.Now().Add(-uplinkQualityWindow + 200*time.Millisecond)}
	server.roomPeerUDPPresence[actor.UIN] = presence
	server.roomPeerUDPMu.Unlock()
	targets := &game.LegacyUDPMulticastPayload{Targets: []game.LegacyUDPMulticastTarget{{PlayerID: peer.Profile.PlayerID, UIN: peer.UIN}}, Data: []byte{1}}
	for number := uint32(4); number <= 40; number++ {
		if number == 10 || number == 11 || number == 20 { // 20 arrives late
			continue
		}
		if number == 40 {
			deliver(serverSocket, second, header(actor, game.LegacyUDPMulticastType, 20), nil, targets)
			time.Sleep(250 * time.Millisecond)
		}
		deliver(serverSocket, second, header(actor, game.LegacyUDPMulticastType, number), nil, targets)
	}
	if !strings.Contains(log.String(), `"event":"udp_uplink_quality"`) || !strings.Contains(log.String(), `"result":"received_35_lost_2"`) {
		t.Fatalf("uplink quality is missing or wrong:\n%s", log.String())
	}
	data := make([]byte, 2048)
	for range 2 { // Type-1 answer, then the first relayed movement
		_ = peerSocket.SetReadDeadline(time.Now().Add(time.Second))
		_, from, err := peerSocket.ReadFromUDP(data)
		if err != nil {
			t.Fatal(err)
		}
		if from.Port != hostSocket.LocalAddr().(*net.UDPAddr).Port {
			t.Fatalf("peer received data from %s, not from the address it registered with", from)
		}
	}
}

// The host's own game must work without the router looping traffic back.
func TestHostPlaysThroughItsOwnAddress(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows allows the second UDP binding this relies on")
	}
	captureWriter, err := capture.Open(t.TempDir() + "/capture.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	server := &Server{
		config: Config{MaxPacketSize: 1 << 20, IdleTimeoutMS: 60_000, Listeners: []ListenerConfig{
			{Name: "game", Network: "tcp", Address: "0.0.0.0:0", Response: ResponseConfig{QQTLoginSuccess: true}},
			{Name: "game-udp", Network: "udp", Address: "0.0.0.0:0"},
		}},
		serverLifecycle: newServerLifecycle(), capture: captureWriter, logWriter: io.Discard,
		directoryHallPayload: []byte("public"), hostHallPayload: []byte("host"),
	}
	server.config.NetworkSettings.ServerIP = "203.0.113.9"
	ctx, cancel := context.WithCancel(context.Background())
	defer func() { cancel(); _ = server.Close() }()
	if err = server.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if len(server.Addresses()) != 3 {
		t.Fatalf("listeners = %+v, want the additional host address", server.Addresses())
	}
	_, tcpPort, _ := net.SplitHostPort(server.Addresses()[0].Address)
	_, udpPort, _ := net.SplitHostPort(server.Addresses()[1].Address)
	for _, test := range []struct{ host, payload string }{{"127.0.0.2", "host"}, {"127.0.0.1", "public"}} {
		tcp, dialErr := net.Dial("tcp4", net.JoinHostPort(test.host, tcpPort))
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		defer tcp.Close()
		var session *connectionSession
		for deadline := time.Now().Add(5 * time.Second); session == nil && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			server.liveMu.RLock()
			for _, live := range server.liveSessions {
				if live.remoteAddress == tcp.LocalAddr().String() {
					session = live
				}
			}
			server.liveMu.RUnlock()
		}
		if session == nil || string(server.hallPayloadFor(session)) != test.payload {
			t.Fatalf("client of %s is sent to the wrong address", test.host)
		}
		// An unconnected socket shows the true source of the answer, which the
		// original client compares with the server address it knows.
		socket, listenErr := net.ListenUDP("udp4", nil)
		if listenErr != nil {
			t.Fatal(listenErr)
		}
		defer socket.Close()
		request := make([]byte, udpCheckLength)
		copy(request, udpCheckRequest)
		target, _ := net.ResolveUDPAddr("udp4", net.JoinHostPort(test.host, udpPort))
		if _, err = socket.WriteToUDP(request, target); err != nil {
			t.Fatal(err)
		}
		_ = socket.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, from, readErr := socket.ReadFromUDP(make([]byte, 100))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if from.String() != target.String() {
			t.Fatalf("answer came from %s, want %s", from, target)
		}
	}
}

func TestMatchReportsPlayersWithoutUDP(t *testing.T) {
	server, actor, _ := newRoomPeerUDPTestServer(t)
	lines := make(chan string, 16)
	server.logWriter = lineChannel(lines)
	server.serverLifecycle = newServerLifecycle()
	server.roomPeerUDPPresence[actor.UIN] = roomPeerUDPEndpoint{PlayerID: 1, Address: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 9}}
	server.scheduleMatchUDPStatus(7)
	results := map[string]string{}
	for len(results) < 2 {
		select {
		case line := <-lines:
			for _, uin := range []string{"1000001", "1000002"} {
				if strings.Contains(line, `"account_id":"`+uin+`"`) && strings.Contains(line, "match_udp_status") {
					results[uin] = line
				}
			}
		case <-time.After(matchUDPStatusDelay + 5*time.Second):
			t.Fatalf("status = %v", results)
		}
	}
	if !strings.Contains(results["1000001"], `"result":"registered"`) || !strings.Contains(results["1000002"], `"result":"missing"`) {
		t.Fatalf("status = %v", results)
	}
}

type lineChannel chan string

func (lines lineChannel) Write(data []byte) (int, error) {
	select {
	case lines <- string(data):
	default:
	}
	return len(data), nil
}

// A real server log showed every UDP datagram of an internet player arriving
// from the host's gateway while the player's TCP kept its public address.
func TestPlayerBehindSourceRewritingRouterIsAccepted(t *testing.T) {
	server, host, friend := newRoomPeerUDPTestServer(t)
	var log bytes.Buffer
	server.logWriter = &log
	host.remoteAddress, friend.remoteAddress = "127.0.0.1:41001", "203.0.113.9:4700"
	socket, hostSocket := listenRoomPeerUDPTest(t), listenRoomPeerUDPTest(t)
	defer socket.Close()
	defer hostSocket.Close()
	gateway := func(port int) *net.UDPAddr { return &net.UDPAddr{IP: net.IPv4(192, 168, 1, 1), Port: port} }
	send := func(session *connectionSession, from *net.UDPAddr, kind game.LegacyUDPMessageType, number uint32, target *connectionSession) {
		t.Helper()
		packet := game.LegacyUDPControlPacket{Header: game.LegacyUDPControlHeader{PlayerID: session.Profile.PlayerID, UIN: session.UIN, Type: kind, PacketNumber: number}}
		if kind == game.LegacyUDPPresenceType {
			packet.Presence = &game.LegacyUDPEndpoint{IPv4: [4]byte{10, 0, 0, 1}, Port: 1}
		} else {
			packet.Multicast = &game.LegacyUDPMulticastPayload{Targets: []game.LegacyUDPMulticastTarget{{PlayerID: target.Profile.PlayerID, UIN: target.UIN}}, Data: []byte{1, 2, 3}}
		}
		data, err := packet.Encode()
		if err != nil {
			t.Fatal(err)
		}
		server.handleLegacyUDPControl(socket, "game-udp", "test", "", from, data)
	}
	friendPort := func() int {
		if presence, found := server.roomPeerUDPPresence[friend.UIN]; found {
			return presence.Address.Port
		}
		return 0
	}
	hostAddress := hostSocket.LocalAddr().(*net.UDPAddr)

	// Strangers who reach the socket directly are still refused.
	send(friend, &net.UDPAddr{IP: net.IPv4(198, 51, 100, 4), Port: 9}, game.LegacyUDPPresenceType, 1, nil)
	if friendPort() != 0 {
		t.Fatal("a foreign public address registered as the player")
	}
	send(host, hostAddress, game.LegacyUDPPresenceType, 1, nil)
	send(friend, gateway(62772), game.LegacyUDPPresenceType, 2, nil)
	if friendPort() != 62772 {
		t.Fatalf("player behind the router was not registered:\n%s", log.String())
	}
	send(friend, gateway(62772), game.LegacyUDPMulticastType, 3, host)
	data := make([]byte, 2048)
	for _, want := range []game.LegacyUDPMessageType{game.LegacyUDPPresenceType, game.LegacyUDPMulticastType} {
		_ = hostSocket.SetReadDeadline(time.Now().Add(time.Second))
		n, _, err := hostSocket.ReadFromUDP(data)
		if err != nil {
			t.Fatal(err)
		}
		if packet, decodeErr := game.DecodeLegacyUDPControlPacket(data[:n]); decodeErr != nil || packet.Header.Type != want {
			t.Fatalf("host received %+v (%v), want type %d", packet.Header, decodeErr, want)
		}
	}

	// The gateway address proves nothing, so an active player keeps the endpoint.
	send(friend, gateway(50000), game.LegacyUDPPresenceType, 900, nil)
	send(friend, gateway(50000), game.LegacyUDPMulticastType, 901, host)
	if friendPort() != 62772 {
		t.Fatal("another internet sender took over an active player")
	}
	server.roomPeerUDPMu.Lock()
	silent := server.roomPeerUDPPresence[friend.UIN]
	silent.lastSeen = time.Now().Add(-maskedSourceHold)
	server.roomPeerUDPPresence[friend.UIN] = silent
	server.roomPeerUDPMu.Unlock()
	send(friend, gateway(50000), game.LegacyUDPMulticastType, 902, host)
	if friendPort() != 50000 {
		t.Fatal("a silent player could not return through a new port")
	}

	// Two players behind one rewritten address and port cannot be told apart.
	host.remoteAddress = "203.0.113.10:5000"
	server.roomPeerUDPMu.Lock()
	delete(server.roomPeerUDPPresence, host.UIN)
	server.roomPeerUDPMu.Unlock()
	send(host, gateway(50000), game.LegacyUDPPresenceType, 1, nil)
	if !strings.Contains(log.String(), `"event":"udp_endpoint_shared"`) {
		t.Fatal("merged players were not reported")
	}
}

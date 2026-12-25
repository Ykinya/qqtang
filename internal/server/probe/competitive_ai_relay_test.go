package probe

import (
	"net"
	"testing"
	"time"

	"qqtang/internal/game/match"
	"qqtang/internal/protocol/game"
)

// Movement between humans must not wait for the AI world. The model runs while
// holding runtime.mu on the room actor; both are held here for the whole test.
func TestHumanMovementIsRelayedWhileAIWorldIsBusy(t *testing.T) {
	const gameID uint32 = 77
	server, actor, peer := newRoomPeerUDPTestServer(t)
	server.serverLifecycle = newServerLifecycle()
	actor.CurrentGameID, peer.CurrentGameID = gameID, gameID
	participants := []match.CompetitiveParticipant{
		{PlayerID: 1, RoleID: 1, TeamID: 1, Source: match.CompetitiveParticipantHuman},
		{PlayerID: 2, RoleID: 2, TeamID: 1, Source: match.CompetitiveParticipantHuman},
		{PlayerID: 20001, RoleID: 3, TeamID: 2, Source: match.CompetitiveParticipantVirtualAI},
	}
	battle, err := match.NewCompetitiveBattle(gameID, 1, 1, participants)
	if err != nil {
		t.Fatal(err)
	}
	runtime := &liveCompetitiveAIRuntime{
		roomID: 7, gameID: gameID, humanIDs: map[uint16]struct{}{1: {}, 2: {}}, virtualIDs: map[uint16]struct{}{20001: {}},
		roomProjections: []competitiveAIRoomProjection{{PlayerID: 20001, UIN: 4_000_000_001}},
		nativePeers:     map[liveCompetitiveAIPeerKey]bool{{humanPlayerID: 1, virtualPlayerID: 20001}: true},
		stop:            make(chan struct{}),
	}
	server.competitiveAIRuntime = map[uint32]*liveCompetitiveAIRuntime{gameID: runtime}
	server.competitiveBattles = map[uint32]*match.CompetitiveBattle{gameID: battle}
	server.config.NetworkSettings.ServerIP = "127.0.0.1"
	defer runtime.stopRuntime()

	serverSocket, actorSocket, peerSocket := listenRoomPeerUDPTest(t), listenRoomPeerUDPTest(t), listenRoomPeerUDPTest(t)
	defer serverSocket.Close()
	defer actorSocket.Close()
	defer peerSocket.Close()
	deliver := func(from *net.UDPConn, packet game.LegacyUDPControlPacket) {
		data, encodeErr := packet.Encode()
		if encodeErr != nil {
			t.Error(encodeErr)
			return
		}
		server.handleLegacyUDPControl(serverSocket, "game-udp", "test", "", from.LocalAddr().(*net.UDPAddr), data)
	}
	for session, socket := range map[*connectionSession]*net.UDPConn{actor: actorSocket, peer: peerSocket} {
		presence := game.LegacyUDPControlPacket{
			Header:   game.LegacyUDPControlHeader{PlayerID: session.Profile.PlayerID, UIN: session.UIN, Type: game.LegacyUDPPresenceType},
			Presence: &game.LegacyUDPEndpoint{IPv4: [4]byte{127, 0, 0, 1}, Port: 1},
		}
		deliver(socket, presence)
		expectLegacyUDPPresenceObserved(t, socket, serverSocket, presence)
	}

	busy, release := make(chan struct{}), make(chan struct{})
	actorDone := make(chan struct{})
	go func() {
		defer close(actorDone)
		_ = runRoomActor(server, 7, "busy-ai-world", func() error {
			runtime.mu.Lock()
			defer runtime.mu.Unlock()
			close(busy)
			<-release
			return nil
		})
	}()
	<-busy

	const packets = 5
	go func() {
		for number := uint32(1); number <= packets; number++ {
			payload, encodeErr := game.EncodeQQTPPPGameplayBatch(game.GameplayBatch{GameID: gameID, Entries: []game.GameplayBatchEntry{{Index: uint16(number), Package: game.GameplayDataPackage{
				PlayerID: 1, Time: 5000 + number, GameID: gameID, MessageIndexes: []uint32{number},
				Messages: []game.BattleMessageData{{Time: 5000 + number, DataID: 0xfffe, Sequence: number, Data: []byte{1}, GameTime: 5000}},
			}}}})
			if encodeErr != nil {
				t.Error(encodeErr)
				return
			}
			deliver(actorSocket, game.LegacyUDPControlPacket{
				Header: game.LegacyUDPControlHeader{PlayerID: 1, UIN: actor.UIN, Type: game.LegacyUDPMulticastType, PacketNumber: number},
				Multicast: &game.LegacyUDPMulticastPayload{Targets: []game.LegacyUDPMulticastTarget{
					{PlayerID: 20001, UIN: 4_000_000_001}, {PlayerID: 2, UIN: peer.UIN},
				}, Data: payload},
			})
			// The periodic rendezvous refresh with an AI shares this goroutine.
			deliver(actorSocket, game.LegacyUDPControlPacket{
				Header:   game.LegacyUDPControlHeader{PlayerID: 1, UIN: actor.UIN, Type: game.LegacyUDPRoomPeerType, PacketNumber: number},
				RoomPeer: &game.LegacyUDPRoomPeerPayload{TargetPlayerID: 20001, TargetUIN: 4_000_000_001, Endpoint: game.LegacyUDPEndpoint{IPv4: [4]byte{127, 0, 0, 1}, Port: 1}},
			})
		}
	}()
	data := make([]byte, game.LegacyUDPMaxDatagramSize)
	for number := 1; number <= packets; number++ {
		_ = peerSocket.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, _, err = peerSocket.ReadFromUDP(data); err != nil {
			t.Fatalf("movement %d waited for the AI world: %v", number, err)
		}
	}

	close(release)
	<-actorDone
	for deadline := time.Now().Add(5 * time.Second); runtime.nativeInboundCount() != packets; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("AI world received %d of %d human packets", runtime.nativeInboundCount(), packets)
		}
	}
}

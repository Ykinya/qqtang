package probe

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"qqtang/internal/game/battleai"
	"qqtang/internal/game/battleengine"
	"qqtang/internal/game/mapdata"
	"qqtang/internal/game/match"
	roomstate "qqtang/internal/game/room"
	"qqtang/internal/protocol/capture"
	"qqtang/internal/protocol/directory"
	"qqtang/internal/protocol/game"
	"qqtang/internal/protocol/qqtea"
	"qqtang/internal/server/application"
)

// This file measures what one player sees of another player's movement. It
// starts the real TCP and UDP listeners on loopback, connects simulated
// clients and timestamps every relayed Type-2 datagram. It is opt-in because
// it takes about a minute and its numbers depend on the machine:
//
//	QQTANG_LATENCY_REPORT=1 go test ./internal/server/probe -run TestMultiplayerLatencyReport -v
//
// The AI scenario uses the shipped model when built with -tags onnxruntime and
// QQTANG_TEST_ONNX_{MODEL,METADATA,RUNTIME} are set. Otherwise a policy that
// sleeps for a similar time stands in. QQTANG_LATENCY_CLIENT_ROOT may name an
// unpacked client directory so the AI plays on a full-size map.

const (
	latencyRoomID = uint16(7)
	latencyGameID = uint32(77)
)

// latencyWrapLog lets this file run unchanged against a server without the
// asynchronous log writer, which keeps before/after comparisons honest.
var latencyWrapLog = func(sink io.Writer) (io.Writer, func()) { return sink, func() {} }

type latencyNetwork struct {
	delay, jitter time.Duration
	loss          float64
}

type latencyScenario struct {
	name       string
	humans, ai int
	rate       int
	network    latencyNetwork
	// consoleFreeze blocks the console half of the log for a while, as
	// selecting text in a Windows console window does.
	consoleFreeze time.Duration
	// diskDelay is added to every log and capture write that reaches a sink.
	diskDelay time.Duration
	// rebind moves the first client to a new UDP source port mid-run.
	rebind bool
}

type latencyConsole struct {
	delay       time.Duration
	frozenUntil atomic.Int64
	file        io.Writer
}

func (console *latencyConsole) Write(data []byte) (int, error) {
	if until := console.frozenUntil.Load(); until != 0 {
		time.Sleep(time.Until(time.Unix(0, until)))
	}
	if console.delay != 0 {
		time.Sleep(console.delay)
	}
	return console.file.Write(data)
}

type latencyClient struct {
	index   int
	session *connectionSession
	tcp     net.Conn
	udp     atomic.Pointer[net.UDPConn]
	random  *rand.Rand
	number  uint32
}

type latencyKey struct {
	sender uint32
	number uint32
}

type latencyRecorder struct {
	mu        sync.Mutex
	sent      map[latencyKey]time.Time
	latencies []time.Duration
	arrivals  map[[2]uint32][]time.Time
	highWater map[[2]uint32]uint32
	stale     int
}

func (recorder *latencyRecorder) receive(receiver uint32, data []byte, at time.Time) {
	if len(data) < game.LegacyUDPControlHeaderSize {
		return
	}
	packet, err := game.DecodeLegacyUDPControlPacket(data)
	if err != nil || packet.Header.Type != game.LegacyUDPMulticastType {
		return
	}
	key := latencyKey{packet.Header.UIN, packet.Header.PacketNumber}
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	sent, ok := recorder.sent[key]
	if !ok {
		return
	}
	route := [2]uint32{packet.Header.UIN, receiver}
	// QQTPPP discards a Type-2 number at or below its high-water mark, so a
	// reordered datagram is as lost to the player as a dropped one.
	if high, seen := recorder.highWater[route]; seen && !legacyUDPSequenceAfter(key.number, high) {
		recorder.stale++
		return
	}
	recorder.highWater[route] = key.number
	recorder.latencies = append(recorder.latencies, at.Sub(sent))
	recorder.arrivals[route] = append(recorder.arrivals[route], at)
}

func latencyPercentile(sorted []time.Duration, fraction float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(float64(len(sorted)-1)*fraction)]
}

func latencyRoomFastPacket(uin uint32, sequence uint16, recipients []uint16, compact []byte) ([]byte, error) {
	plaintext := make([]byte, 14, 64+len(compact))
	binary.BigEndian.PutUint16(plaintext[6:8], sequence)
	binary.BigEndian.PutUint16(plaintext[8:10], 1)
	binary.BigEndian.PutUint16(plaintext[10:12], 0xffff)
	binary.BigEndian.PutUint16(plaintext[12:14], 1)
	plaintext = append(plaintext, 1, 0, 0, 0, 0, 0, 0, 0, 0)
	plaintext = binary.BigEndian.AppendUint16(plaintext, uint16(len(compact)))
	plaintext = append(plaintext, compact...)
	ciphertext, err := qqtea.Encrypt(plaintext, directory.LocalKey)
	if err != nil {
		return nil, err
	}
	st := []byte{0, 0x65, byte(len(recipients))}
	for _, playerID := range recipients {
		st = binary.BigEndian.AppendUint16(st, playerID)
	}
	packet := make([]byte, 18, 18+len(st)+len(ciphertext))
	binary.BigEndian.PutUint32(packet[4:8], uint32(sequence))
	binary.BigEndian.PutUint16(packet[8:10], sequence)
	binary.BigEndian.PutUint16(packet[10:12], 0xffff)
	binary.BigEndian.PutUint32(packet[12:16], uin)
	packet[16], packet[17] = 1, byte(len(st))
	packet = append(append(packet, st...), ciphertext...)
	binary.BigEndian.PutUint32(packet[0:4], uint32(len(packet)))
	return packet, nil
}

func latencyMap(t *testing.T, limit byte) mapdata.CompetitiveMap {
	root := os.Getenv("QQTANG_LATENCY_CLIENT_ROOT")
	if root == "" {
		return testCompetitiveAIMap(limit)
	}
	catalog, err := mapdata.LoadCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range catalog.CompetitiveIDs() {
		if selected, ok := catalog.CompetitiveMap(id); ok && selected.NativeRule == 1 && selected.PlayerLimit >= 8 && len(selected.Battlefield.Cells) >= 150 {
			return selected
		}
	}
	t.Fatal("client root has no full-size ordinary map")
	return mapdata.CompetitiveMap{}
}

func latencyPolicy(t *testing.T) battleengine.Policy {
	if model := os.Getenv("QQTANG_TEST_ONNX_MODEL"); model != "" {
		loaded, err := battleai.LoadDeploymentPolicy(battleai.DeploymentPolicyConfig{
			Backend: battleai.DeploymentBackendONNXRuntime, ModelPath: model,
			MetadataPath:      os.Getenv("QQTANG_TEST_ONNX_METADATA"),
			SharedLibraryPath: os.Getenv("QQTANG_TEST_ONNX_RUNTIME"),
			IntraOpThreads:    1, InterOpThreads: 1,
			ActorPolicyConfig: battleai.ActorPolicyConfig{DangerHorizonMS: 3_500, DecisionMS: 100},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = loaded.Closer.Close() })
		return loaded.Policy
	}
	return battleengine.PolicyFunc(func(observation battleengine.Observation, _ []battleengine.Action) (battleengine.Action, error) {
		time.Sleep(8 * time.Millisecond)
		return battleengine.Action{PlayerID: observation.PlayerID}, nil
	})
}

func TestMultiplayerLatencyReport(t *testing.T) {
	if os.Getenv("QQTANG_LATENCY_REPORT") == "" {
		t.Skip("set QQTANG_LATENCY_REPORT=1 to measure relay latency")
	}
	far := latencyNetwork{delay: 40 * time.Millisecond, jitter: 10 * time.Millisecond, loss: 0.02}
	for _, scenario := range []latencyScenario{
		{name: "8-humans-clean", humans: 8, rate: 30},
		{name: "4-humans-4-ai-clean", humans: 4, ai: 4, rate: 30},
		{name: "2-humans-6-ai-clean", humans: 2, ai: 6, rate: 30},
		{name: "8-humans-slow-log-sink", humans: 8, rate: 30, diskDelay: 2 * time.Millisecond},
		{name: "4-humans-console-frozen-2s", humans: 4, rate: 30, consoleFreeze: 2 * time.Second},
		{name: "4-humans-udp-port-changes", humans: 4, rate: 30, rebind: true},
		{name: "4-humans-40ms-jitter-2%loss", humans: 4, rate: 30, network: far},
		{name: "4-humans-4-ai-40ms-jitter-2%loss", humans: 4, ai: 4, rate: 30, network: far},
	} {
		t.Run(scenario.name, func(t *testing.T) { runLatencyScenario(t, scenario) })
	}
}

func runLatencyScenario(t *testing.T, scenario latencyScenario) {
	root := t.TempDir()
	logs := make([]*latencyConsole, 0, 2)
	for _, name := range []string{"stdout.log", "server.jsonl"} {
		file, err := os.Create(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = file.Close() })
		logs = append(logs, &latencyConsole{delay: scenario.diskDelay, file: file})
	}
	captureWriter, err := capture.Open(filepath.Join(root, "capture.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	stdout, flushStdout := latencyWrapLog(logs[0])
	logFile, flushLog := latencyWrapLog(logs[1])
	server := &Server{
		config: Config{
			MaxPacketSize: 1 << 20, IdleTimeoutMS: 60_000,
			Listeners: []ListenerConfig{
				{Name: "game", Network: "tcp", Address: "127.0.0.1:0", Response: ResponseConfig{QQTLoginSuccess: true, QQTGameEventRelay: true}},
				{Name: "game-udp", Network: "udp", Address: "127.0.0.1:0"},
			},
		},
		serverLifecycle: newServerLifecycle(), capture: captureWriter,
		logWriter: io.MultiWriter(stdout, logFile), world: application.NewWorld(),
		competitiveBattles:   make(map[uint32]*match.CompetitiveBattle),
		competitiveAIRuntime: make(map[uint32]*liveCompetitiveAIRuntime),
	}
	server.config.NetworkSettings.ServerIP = "127.0.0.1"
	ctx, cancel := context.WithCancel(context.Background())
	if err := server.Start(ctx); err != nil {
		t.Fatal(err)
	}
	var (
		workers   sync.WaitGroup
		socketsMu sync.Mutex
		sockets   []io.Closer
	)
	closeLater := func(socket io.Closer) {
		socketsMu.Lock()
		sockets = append(sockets, socket)
		socketsMu.Unlock()
	}
	defer func() {
		for _, console := range logs {
			console.frozenUntil.Store(0)
		}
		cancel()
		_ = server.Close()
		socketsMu.Lock()
		for _, socket := range sockets {
			_ = socket.Close()
		}
		socketsMu.Unlock()
		workers.Wait()
		flushStdout()
		flushLog()
	}()

	recorder := &latencyRecorder{
		sent: make(map[latencyKey]time.Time), arrivals: make(map[[2]uint32][]time.Time),
		highWater: make(map[[2]uint32]uint32),
	}
	udpAddress, err := net.ResolveUDPAddr("udp4", server.Addresses()[1].Address)
	if err != nil {
		t.Fatal(err)
	}
	receive := func(client *latencyClient, socket *net.UDPConn, random *rand.Rand) {
		defer workers.Done()
		buffer := make([]byte, 2048)
		for {
			n, _, readErr := socket.ReadFromUDP(buffer)
			if readErr != nil {
				return
			}
			at := time.Now()
			data := append([]byte(nil), buffer[:n]...)
			uin := client.session.UIN
			if hold, dropped := scenario.network.shape(random); dropped {
				continue
			} else if hold > 0 {
				time.AfterFunc(hold, func() { recorder.receive(uin, data, time.Now()) })
			} else {
				recorder.receive(uin, data, at)
			}
		}
	}
	listen := func(client *latencyClient) {
		socket, listenErr := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if listenErr != nil {
			t.Fatal(listenErr)
		}
		closeLater(socket)
		client.udp.Store(socket)
		workers.Add(1)
		go receive(client, socket, rand.New(rand.NewSource(int64(1000+client.index))))
	}

	clients := make([]*latencyClient, scenario.humans)
	participants := make([]match.CompetitiveParticipant, 0, scenario.humans+scenario.ai)
	for index := range clients {
		connection, dialErr := net.Dial("tcp4", server.Addresses()[0].Address)
		if dialErr != nil {
			t.Fatal(dialErr)
		}
		closeLater(connection)
		workers.Add(1)
		go func() { defer workers.Done(); _, _ = io.Copy(io.Discard, connection) }()
		var session *connectionSession
		for deadline := time.Now().Add(2 * time.Second); session == nil && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			server.liveMu.RLock()
			for _, live := range server.liveSessions {
				if live.remoteAddress == connection.LocalAddr().String() {
					session = live
				}
			}
			server.liveMu.RUnlock()
		}
		if session == nil {
			t.Fatal("simulated client was not accepted")
		}
		profile := game.DefaultPlayerProfile()
		profile.PlayerID, profile.GameInfo.RoleID = uint16(index+1), 7
		session.Profile = profile
		session.setUIN(uint32(1_000_001 + index))
		teamID := byte(index%2 + 1)
		if index == 0 {
			err = server.createSessionRoom(session, latencyRoomID, byte(roomstate.GameTypeCompetitiveNoItem))
		} else {
			if err = server.worldState().EnterLobby(session.UIN, profile); err == nil {
				_, err = server.worldState().JoinRoom(session.UIN, profile, latencyRoomID, 7, teamID)
			}
			session.setRoomID(latencyRoomID)
			session.worldUIN = session.UIN
			if err == nil {
				_, err = server.worldState().SetReady(session.UIN, true)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		participants = append(participants, match.CompetitiveParticipant{PlayerID: profile.PlayerID, RoleID: 7, TeamID: teamID, Source: match.CompetitiveParticipantHuman})
		clients[index] = &latencyClient{index: index, session: session, tcp: connection, random: rand.New(rand.NewSource(int64(index + 1)))}
	}
	if _, err = server.worldState().StartMatchWithIDOptions(clients[0].session.UIN, latencyGameID, roomstate.StartValidationOptions{}); err != nil {
		t.Fatal(err)
	}
	virtual := make([]game.LegacyUDPMulticastTarget, 0, scenario.ai)
	for index := range scenario.ai {
		playerID := uint16(20_001 + index)
		participants = append(participants, match.CompetitiveParticipant{PlayerID: playerID, RoleID: 2, TeamID: byte(index%2 + 1), Source: match.CompetitiveParticipantVirtualAI})
		virtual = append(virtual, game.LegacyUDPMulticastTarget{PlayerID: playerID, UIN: uint32(4_000_000_000 + index)})
	}
	battle, err := match.NewCompetitiveBattle(latencyGameID, 1, 1, participants)
	if err != nil {
		t.Fatal(err)
	}
	server.battleMu.Lock()
	server.competitiveBattles[latencyGameID] = battle
	server.battleMu.Unlock()
	for _, client := range clients {
		client.session.mu.Lock()
		client.session.CurrentGameID = latencyGameID
		client.session.mu.Unlock()
		listen(client)
		client.number++
		client.sendPresence(t, udpAddress)
	}
	time.Sleep(50 * time.Millisecond)
	if scenario.ai != 0 {
		runtime, runtimeErr := newLiveCompetitiveAIRuntime(latencyRoomID, latencyMap(t, byte(scenario.humans+scenario.ai)),
			game.GameBeginData{GameID: latencyGameID, SpawnSeed: 11, ItemSeed: 22}, participants, false, latencyPolicy(t), 100)
		if runtimeErr != nil {
			t.Fatal(runtimeErr)
		}
		for index, target := range virtual {
			runtime.roomProjections = append(runtime.roomProjections, competitiveAIRoomProjection{PlayerID: target.PlayerID, UIN: target.UIN})
			for _, client := range clients {
				runtime.nativePeers[liveCompetitiveAIPeerKey{humanPlayerID: client.session.Profile.PlayerID, virtualPlayerID: virtual[index].PlayerID}] = true
			}
		}
		server.installCompetitiveAIRuntime(runtime)
		time.Sleep(competitiveAINativeStartDelay + 200*time.Millisecond)
	}

	const duration = 4 * time.Second
	expected := atomic.Int64{}
	started := time.Now()
	var senders sync.WaitGroup
	for _, client := range clients {
		senders.Add(1)
		go func() {
			defer senders.Done()
			client.play(t, server, scenario, clients, virtual, udpAddress, recorder, &expected, started, duration, listen)
		}()
	}
	if scenario.consoleFreeze != 0 {
		time.Sleep(time.Second)
		logs[0].frozenUntil.Store(time.Now().Add(scenario.consoleFreeze).UnixNano())
	}
	senders.Wait()
	time.Sleep(400*time.Millisecond + scenario.network.delay*3)

	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	sorted := append([]time.Duration(nil), recorder.latencies...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	stalls, worst := 0, time.Duration(0)
	for _, arrivals := range recorder.arrivals {
		sort.Slice(arrivals, func(i, j int) bool { return arrivals[i].Before(arrivals[j]) })
		for index := 1; index < len(arrivals); index++ {
			gap := arrivals[index].Sub(arrivals[index-1])
			worst = max(worst, gap)
			if gap >= 150*time.Millisecond {
				stalls++
			}
		}
	}
	milliseconds := func(value time.Duration) string { return fmt.Sprintf("%.2f", float64(value.Microseconds())/1000) }
	t.Logf("RESULT %-34s delivered %5.1f%% p50 %s p95 %s p99 %s max %s ms; freezes>=150ms %d, longest gap %s ms, reordered %d",
		scenario.name, 100*float64(len(sorted))/float64(expected.Load()),
		milliseconds(latencyPercentile(sorted, 0.50)), milliseconds(latencyPercentile(sorted, 0.95)),
		milliseconds(latencyPercentile(sorted, 0.99)), milliseconds(latencyPercentile(sorted, 1)),
		stalls, milliseconds(worst), recorder.stale)
}

func (network latencyNetwork) shape(random *rand.Rand) (time.Duration, bool) {
	if network.loss > 0 && random.Float64() < network.loss {
		return 0, true
	}
	if network.jitter == 0 {
		return network.delay, false
	}
	return network.delay + time.Duration(random.Int63n(int64(network.jitter))), false
}

func (client *latencyClient) sendPresence(t *testing.T, server *net.UDPAddr) {
	socket := client.udp.Load()
	data, err := (game.LegacyUDPControlPacket{
		Header:   game.LegacyUDPControlHeader{PacketNumber: client.number, PlayerID: client.session.Profile.PlayerID, UIN: client.session.UIN, Type: game.LegacyUDPPresenceType},
		Presence: &game.LegacyUDPEndpoint{IPv4: [4]byte{127, 0, 0, 1}, Port: uint16(socket.LocalAddr().(*net.UDPAddr).Port)},
	}).Encode()
	if err != nil {
		t.Error(err)
		return
	}
	_, _ = socket.WriteToUDP(data, server)
}

// play mirrors the documented client: one Type-2 datagram per target for each
// movement sample, plus one reliable 0x0065 upload of the same package.
func (client *latencyClient) play(t *testing.T, server *Server, scenario latencyScenario, clients []*latencyClient, virtual []game.LegacyUDPMulticastTarget, address *net.UDPAddr, recorder *latencyRecorder, expected *atomic.Int64, started time.Time, duration time.Duration, listen func(*latencyClient)) {
	playerID, uin := client.session.Profile.PlayerID, client.session.UIN
	targets := make([]game.LegacyUDPMulticastTarget, 0, len(clients)+len(virtual))
	recipients := make([]uint16, 0, cap(targets))
	for _, peer := range clients {
		if peer != client {
			targets = append(targets, game.LegacyUDPMulticastTarget{PlayerID: peer.session.Profile.PlayerID, UIN: peer.session.UIN})
		}
	}
	targets = append(targets, virtual...)
	for _, target := range targets {
		recipients = append(recipients, target.PlayerID)
	}
	interval := time.Second / time.Duration(scenario.rate)
	time.Sleep(interval * time.Duration(client.index) / time.Duration(len(clients)))
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	rebound := false
	for sequence := uint32(1); time.Since(started) < duration; sequence++ {
		<-ticker.C
		if scenario.rebind && client.index == 0 && !rebound && time.Since(started) > duration/3 {
			listen(client)
			rebound = true
		}
		clock := uint32(battleengine.NativeRoundStartClockMS) + uint32(time.Since(started).Milliseconds())
		body, err := (game.PlayerMove{PlayerID: playerID, Entries: []game.PlayerMoveEntry{{PlayerID: playerID, Move: game.PlayerMoveSequence{
			Sequence: uint16(sequence), TimeStamp: clock, CurrentPosX: 60, CurrentPosY: 60, EndPosX: 60, EndPosY: 60, WalkAndDirection: 0, Speed: 8,
		}}}}).MarshalNetworkBinary()
		if err != nil {
			t.Error(err)
			return
		}
		pack := game.GameplayDataPackage{PlayerID: playerID, Time: clock, GameID: latencyGameID, MessageIndexes: []uint32{sequence},
			Messages: []game.BattleMessageData{{Time: clock, DataID: uint32(game.PlayerMoveSchema), Sequence: sequence, Data: body, GameTime: clock}}}
		payload, err := game.EncodeQQTPPPGameplayBatch(game.GameplayBatch{GameID: latencyGameID, Entries: []game.GameplayBatchEntry{{Index: uint16(sequence), Package: pack}}})
		if err != nil {
			t.Error(err)
			return
		}
		for index, target := range targets {
			client.number++
			data, encodeErr := (game.LegacyUDPControlPacket{
				Header:    game.LegacyUDPControlHeader{PacketNumber: client.number, PlayerID: playerID, UIN: uin, Type: game.LegacyUDPMulticastType},
				Multicast: &game.LegacyUDPMulticastPayload{Targets: []game.LegacyUDPMulticastTarget{target}, Data: payload},
			}).Encode()
			if encodeErr != nil {
				t.Error(encodeErr)
				return
			}
			if index < len(clients)-1 {
				expected.Add(1)
				recorder.mu.Lock()
				recorder.sent[latencyKey{uin, client.number}] = time.Now()
				recorder.mu.Unlock()
			}
			socket := client.udp.Load()
			if hold, dropped := scenario.network.shape(client.random); dropped {
				continue
			} else if hold > 0 {
				time.AfterFunc(hold, func() { _, _ = socket.WriteToUDP(data, address) })
			} else {
				_, _ = socket.WriteToUDP(data, address)
			}
		}
		compact, err := pack.MarshalNetworkBinary()
		if err == nil {
			var upload []byte
			if upload, err = latencyRoomFastPacket(uin, uint16(sequence), recipients, compact); err == nil {
				_, err = client.tcp.Write(upload)
			}
		}
		if err != nil {
			t.Error(err)
			return
		}
	}
}

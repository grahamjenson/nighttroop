# Socket.IO

`github.com/grahamjenson/nighttroop/modules/socketio` is a Socket.IO server and client in Go. `github.com/grahamjenson/nighttroop/modules/socketio/engineio` is the Engine.IO protocol below
it. It imports a websocket library (`gorilla/websocket`) and a rate limiter (`golang.org/x/time`).

| It speaks | For |
| --- | --- |
| Socket.IO v5 on Engine.IO v4 (`EIO=4`) | Socket.IO v3 and v4 clients |
| Socket.IO v4 on Engine.IO v3 (`EIO=3`) | Socket.IO v2 clients |

- A client can connect by HTTP long-polling or by a websocket, and can upgrade from the first to the second.
- It has namespaces, rooms, acknowledgements, and a check of each connection (`Use`).
- It does not have binary packets (`ErrBinary`), and it does not send an event to other servers: each server sends
  only to its own sockets.

## A server

```go
server := socketio.NewServer(engineio.Config{})
main := server.Of(socketio.DefaultNamespace)
main.OnConnection(func(socket *socketio.Socket) {
	socket.Join("readers")
	socket.On("hello", func(args []json.RawMessage, ack func(args ...any)) {
		if ack != nil { // nil unless the client asked for an answer
			ack("hello")
		}
	})
})
mux.Handle("/socket.io/", server) // a Server is an http.Handler

main.EmitTo("readers", "news", map[string]int{"count": 3})
```

| Call | What it does |
| --- | --- |
| `server.Of(name)` | The namespace, made on first use. A client can join only a namespace made here |
| `namespace.Use(func)` | A check that each socket must pass to connect. Its error goes to the client |
| `namespace.OnConnection(func)` | Runs for each socket that connects. Add the event handlers of the socket here |
| `namespace.Emit`, `namespace.EmitTo(room, …)` | Send an event to each socket, or to each socket of a room |
| `namespace.Count()`, `namespace.InRoom(room)` | How many sockets are connected, or are in a room |
| `socket.On(event, handler)` | Handle an event from the client |
| `socket.Emit(event, args…)` | Send an event to this socket |
| `socket.Join(room)`, `socket.Leave(room)` | Put the socket in a room, or take it out |
| `socket.OnDisconnect(func)` | Runs one time, when the socket closes |
| `socket.Request()` | The HTTP request of the handshake: its headers, its query and its address |
| `server.Close()` | Disconnect each client |

- A handler of one socket runs in order, one at a time. Do not block in it.
- Each argument of an event is JSON. `ParseEvent` and `EventData` read and write the data of an event packet.

## Limits against abuse

`engineio.Config` has the limits. A zero value takes the default.

| Field | Default | What it limits |
| --- | --- | --- |
| `MaxSessions` | 10,000 | Sessions open at one time |
| `MaxPayload` | 100 KB | One POST body or websocket message |
| `MaxPacketRate` | 20 a second | Packets from one client |
| `MaxBuffered`, `MaxBufferedBytes` | 1,000 packets, 2 MB | What waits for a slow client before the server closes it |
| `ClientKey`, `MaxUnauthorized` | No limit | Sessions of one client (for example, one IP) that are not authorized. Call `socket.Authorize()` when a socket proves who it is |
| `MaxPerHolder` | No limit | Sessions of one identity. Call `socket.Hold(identity)` |
| `ReplaceUnauthorized` | Off | A full server closes its oldest session that is not authorized, to open a new one |
| `CheckOrigin` | Same origin | The browser origins that can open a websocket |

Use `engineio.WithClosing` for the `BaseContext` of the HTTP server, so each session closes when the server stops.

## A client

```go
client, err := socketio.Dial(ctx, "http://localhost:8080/socket.io/", engineio.V4, http.DefaultClient)
err = client.Connect(ctx, socketio.DefaultNamespace, nil) // nil: no auth
answer, err := client.EmitWithAck(ctx, socketio.DefaultNamespace, "hello", "Ana")
```

- `NewClient`, then `On`, then `Open`, sets the handlers before the first event can come.
- `DialOverWebSocket` uses a websocket from the start. `Upgrade` moves a polling client to a websocket.
- The client does not connect again by itself. `Done()` closes when the connection closes.

[example_test.go](example_test.go) is a server and a client, as a test.

## In Nighttroop

The server uses it for the live updates of Nightscout clients (`server/nightscoutapi/nsapi/nswebsockets`). The tests
of the server use the client.

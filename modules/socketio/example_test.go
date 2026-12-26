package socketio_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"

	"github.com/grahamjenson/nighttroop/modules/socketio"
	"github.com/grahamjenson/nighttroop/modules/socketio/engineio"
)

// A server that answers an event, and a client that sends it
func Example() {
	server := socketio.NewServer(engineio.Config{})
	defer server.Close()
	main := server.Of(socketio.DefaultNamespace)
	main.OnConnection(func(socket *socketio.Socket) {
		socket.Join("readers")
		socket.On("hello", func(args []json.RawMessage, ack func(args ...any)) {
			var name string
			_ = json.Unmarshal(args[0], &name)
			if ack != nil {
				ack("hello " + name)
			}
		})
	})
	ts := httptest.NewServer(server) // in a program: mux.Handle("/socket.io/", server)
	defer ts.Close()

	ctx := context.Background()
	client, err := socketio.Dial(ctx, ts.URL+"/socket.io/", engineio.V4, ts.Client())
	if err != nil {
		panic(err)
	}
	defer client.Close()
	if err := client.Connect(ctx, socketio.DefaultNamespace, nil); err != nil {
		panic(err)
	}
	answer, err := client.EmitWithAck(ctx, socketio.DefaultNamespace, "hello", "Ana")
	fmt.Println(string(answer[0]), err)
	// Output:
	// "hello Ana" <nil>
}

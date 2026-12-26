package websocket_router

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	v1 "github.com/haierkeys/fast-note-sync-service/internal/proto/v1"
	"google.golang.org/protobuf/proto"
)

func TestNoteModifyReceiptWire(t *testing.T) {
	for _, id := range []string{"", "n-abc-1"} {
		data, err := proto.Marshal(&v1.NoteModifyOrCreateRequest{Path: "a.md", ClientOpId: id})
		if err != nil {
			t.Fatal(err)
		}
		var req dto.NoteModifyOrCreateRequest
		if ok, err := DeReceiveProtobufToDTO(NoteReceiveModify, data, &req); !ok || err != nil || req.ClientOpID != id || req.Path != "a.md" {
			t.Fatalf("decode %v %v %#v", ok, err, req)
		}
		ack := dto.NoteModifyAckMessage{ClientOpID: req.ClientOpID, Path: req.Path}
		payload, err := enSendDataPayload(NoteModifyAck, ack)
		if err != nil {
			t.Fatal(err)
		}
		if id != "" && (hex.EncodeToString(data) != "1204612e6d646a076e2d6162632d31" || hex.EncodeToString(payload) != "1204612e6d6422076e2d6162632d31") {
			t.Fatal("wire format differs from the client fixture")
		}
		var got v1.NoteModifyAckMessage
		if err = proto.Unmarshal(payload, &got); err != nil || got.ClientOpId != id || got.Path != req.Path {
			t.Fatalf("unexpected note receipt %v %v", &got, err)
		}
		wire, err := json.Marshal(ack)
		if err != nil || bytes.Contains(wire, []byte("clientOpId")) != (id != "") {
			t.Fatalf("unexpected JSON %s %v", wire, err)
		}
		var decoded dto.NoteModifyOrCreateRequest
		if err = json.Unmarshal(wire, &decoded); err != nil || decoded.ClientOpID != id {
			t.Fatalf("unexpected request ID %q %v", decoded.ClientOpID, err)
		}
	}
}

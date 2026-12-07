package recorder

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gitdek/onair/core/session/session"
)

// These 30 snapshots were captured from the base's unchanged delivery package
// and its pinned v0.1.0 dependency, using the same Delivery.fault seam as
// TestAKillAtEveryStepIsCarriedOnWithoutASecondCopy. Each run stopped at the next
// occurrence of keeping, kept, linked or published. Record and Temp are verbatim
// JSON values except for movie.mp4/FOLDER placeholders. Hidden -1 means the whole
// joined file; Named/Linked describe the actual publication inode relationship.
// This lets outer-session recovery replay real delivery save points without
// adding a production fault API or changing delivery_test.go's existing sweep.
type deliverySnapshot45 struct {
	Point         string
	Record, Temp  json.RawMessage
	Hidden        int
	Named, Linked bool
}

func TestSessionsDeliverySavePointSnapshots(t *testing.T) {
	// Resolve the proposed production API before using fixtures, so absence is
	// a completed assertion failure on the independent base.
	probe := new45(t)
	probe.open()
	var snapshots []deliverySnapshot45
	must45(t, json.Unmarshal([]byte(deliverySnapshots45), &snapshots))
	if len(snapshots) != 30 {
		t.Fatal("delivery snapshot coverage changed")
	}
	for i, s := range snapshots {
		t.Run(fmt.Sprintf("%02d-%s", i+1, s.Point), func(t *testing.T) {
			p := new45(t)
			p.opts.Boundary = func(at string) error {
				if at == "pieces/1/before-handover" {
					return cut45
				}
				return nil
			}
			p.open()
			id, token, dir := p.live(1)
			must45(t, p.d.Stop(0, ""))
			_ = p.d.Report(token, Finished, "")
			if err := wait45(p.d); err == nil {
				t.Fatal("did not stop before delivery")
			}
			k := pieces45(t, dir)
			if k.Core.Meta.Phase != "Handover" || saved45(t, p.root).Records[id].Phase != session.QueuedPhase {
				t.Fatal("outer records are not waiting for delivery")
			}
			movie := read45(t, filepath.Join(dir, k.JoinedName))
			replace := func(b []byte) []byte {
				name, e := json.Marshal(k.JoinedName)
				must45(t, e)
				folder, e := json.Marshal(p.folder)
				must45(t, e)
				b = bytes.ReplaceAll(b, []byte("\"movie.mp4\""), name)
				return bytes.ReplaceAll(b, []byte("\"FOLDER\""), folder)
			}
			write45(t, filepath.Join(dir, "handover.json"), replace(s.Record))
			if len(s.Temp) != 0 && string(s.Temp) != "null" {
				write45(t, filepath.Join(dir, ".handover.json.part"), replace(s.Temp))
			}
			hidden, named := filepath.Join(p.folder, "."+k.JoinedName), filepath.Join(p.folder, k.JoinedName)
			if s.Hidden != 0 {
				b := movie
				if s.Hidden > 0 {
					b = b[:s.Hidden]
				}
				write45(t, hidden, b)
			}
			if s.Named {
				if s.Linked {
					must45(t, os.Link(hidden, named))
				} else {
					write45(t, named, movie)
				}
			}
			before, _ := os.Stat(named)
			p.opts.Boundary = nil
			p.open()
			p.wait()
			if n := p.endNotice(id); n.Result.Outcome != session.Handed || n.Path != named {
				t.Fatalf("snapshot did not finish the accepted session: %+v", n)
			}
			if !bytes.Equal(read45(t, named), movie) || len(archive45(t, p.folder)) != 1 {
				t.Fatal("snapshot recovery changed bytes or made another archive file")
			}
			if before != nil {
				after, e := os.Stat(named)
				must45(t, e)
				if !os.SameFile(before, after) {
					t.Fatal("named delivery was copied again")
				}
			}
			if _, e := os.Stat(hidden); !os.IsNotExist(e) {
				t.Fatal("publication's hidden copy remains")
			}
			p.clearNotices()
			p.open()
			p.wait()
			if len(p.notes("end")) != 0 || len(archive45(t, p.folder)) != 1 {
				t.Fatal("snapshot replayed an acknowledged end")
			}
		})
	}
}

const deliverySnapshots45 = `[
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":0,"Phase":0,"Reason":0,"Attempt":0,"Round":0,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}}},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}}},"Hidden":0,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}}},"Temp":null,"Hidden":0,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}}},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":0,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":0,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":0,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":0,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"reply":2}},"Hidden":0,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"reply":2}},"Temp":null,"Hidden":0,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":1,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":1,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":1,"CleanupTry":0}},"reply":2}},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":0,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":0,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":0,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":0,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"reply":1}},"Hidden":-1,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"reply":1}},"Temp":null,"Hidden":-1,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":4,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":2,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":4,"CleanupTry":0}},"reply":1}},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":-1,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":-1,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":-1,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":-1,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"reply":3}},"Hidden":-1,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"reply":3}},"Temp":null,"Hidden":-1,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":5,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"HiddenVerified":false,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":3,"Target":0,"ID":{"Attempt":1,"Round":1,"Phase":5,"CleanupTry":0}},"reply":3}},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":-1,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":-1,"Named":false,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Hidden":-1,"Named":false,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":-1,"Named":false,"Linked":false},
{"Point":"linked","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":-1,"Named":true,"Linked":true},
{"Point":"published","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Temp":null,"Hidden":0,"Named":true,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER"},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"reply":1}},"Hidden":0,"Named":true,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"reply":1}},"Temp":null,"Hidden":0,"Named":true,"Linked":false},
{"Point":"keeping","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":1,"Phase":7,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":0,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":false}},"folder":"FOLDER","result":{"request":{"Kind":4,"Target":1,"ID":{"Attempt":1,"Round":1,"Phase":7,"CleanupTry":0}},"reply":1}},"Temp":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":2,"Phase":9,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":1,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":true}},"folder":"FOLDER","handedOver":"2026-12-07T15:00:00Z"},"Hidden":0,"Named":true,"Linked":false},
{"Point":"kept","Record":{"version":1,"core":{"Recording":"movie.mp4","DifferenceLimit":3,"Record":{"Outcome":2,"Phase":9,"Reason":0,"Attempt":1,"Round":1,"Differences":0,"Cleanup":1,"CleanupReason":0,"CleanupTry":0,"Intent":{"Kind":0,"Target":0,"ID":{"Attempt":0,"Round":0,"Phase":0,"CleanupTry":0}},"HiddenVerified":true,"NamedVerified":true}},"folder":"FOLDER","handedOver":"2026-12-07T15:00:00Z"},"Temp":null,"Hidden":0,"Named":true,"Linked":false}
]`

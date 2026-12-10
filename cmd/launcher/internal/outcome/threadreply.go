package outcome

import (
	"encoding/json"

	"spindrift.dev/launcher/internal/signalwire"
)

// ThreadReplyToken is the exact SPINDRIFT_THREAD_REPLY marker literal: the
// log-carrier twin of the signal socket's /thread-reply route, scanned by
// ThreadRepliesInLog. Generated from the markerChannels registry.
const ThreadReplyToken = markerChannelThreadReplyToken

// ThreadRepliesInLog decodes every verifying SPINDRIFT_THREAD_REPLY <nonce>
// <base64-JSON ThreadReply> line in the file at path into the dispositions
// the socket buffer would hold: latest per TargetID wins, ids in first-arrival
// order. A line whose payload is not a valid ThreadReply (bad JSON, unknown
// kind or disposition, a decline with no reason, an addressed with no body on
// a botOnly thread) is dropped and counted Malformed, exactly as the socket
// rejects it. The scan does not dedupe repeated lines, so a repeat of an
// earlier reply still supersedes a later one for the same target. A line
// naming a new target past signalwire.MaxThreadReplyTargets is dropped and
// counted Malformed, as the socket rejects it.
func ThreadRepliesInLog(path, expectedNonce string, botOnly map[string]bool) ([]signalwire.ThreadReply, Rejections, error) {
	payloads, rejected, err := scanSignalLines(path, ThreadReplyToken, expectedNonce, false)
	if err != nil {
		return nil, Rejections{}, err
	}
	var replies []signalwire.ThreadReply
	for _, p := range payloads {
		var r signalwire.ThreadReply
		if json.Unmarshal([]byte(p), &r) != nil || r.Validate(botOnly) != nil {
			rejected.Malformed++
			continue
		}
		var ok bool
		if replies, _, ok = signalwire.SupersedeByTarget(replies, r, func(o signalwire.ThreadReply) string { return o.TargetID }, signalwire.MaxThreadReplyTargets); !ok {
			rejected.Malformed++
		}
	}
	return replies, rejected, nil
}

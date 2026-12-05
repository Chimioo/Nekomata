package gateway

import (
	"context"
	"encoding/base64"

	"nekomata/api"
)

// dispatchFiles owns the files slice of the NMP method table. Scope and auth
// checks happen earlier in Dispatch; this function only routes methods.
func (s *Server) dispatchFiles(ctx context.Context, connID string, req api.Request, p map[string]any, ac api.AdvancedCore, adv bool) (any, *api.RPCError) {
	switch req.Method {
	case "fs/list":
		if !adv {
			return unsupported()
		}
		list, err := ac.FSList(pstr(p, "workspace_id", "project_id"), pstr(p, "path"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"entries": list}, nil
	case "fs/read":
		if !adv {
			return unsupported()
		}
		content, err := ac.FSRead(pstr(p, "workspace_id", "project_id"), pstr(p, "path"), int(pint(p, "offset")), int(pint(p, "limit")))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"content": content}, nil
	case "fs/write":
		if !adv {
			return unsupported()
		}
		n, err := ac.FSWrite(pstr(p, "workspace_id", "project_id"), pstr(p, "path"), pstr(p, "content", "text"))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"ok": true, "bytes": n}, nil
	case "blob/put":
		if !adv {
			return unsupported()
		}
		data, err := base64.StdEncoding.DecodeString(pstr(p, "bytes_b64", "bytesB64"))
		if err != nil {
			return nil, api.NewError(api.CodeBadParams, "bad bytes_b64", "invalid_config", false)
		}
		res, err := ac.BlobPut(pstr(p, "blob_id", "blobId"), int(pint(p, "chunk_index", "chunkIndex")), data, pbool(p, "eof"), pstr(p, "mime"))
		if err != nil {
			return nil, toRPC(err)
		}
		return res, nil
	case "blob/get":
		if !adv {
			return unsupported()
		}
		b, eof, total, err := ac.BlobGet(pstr(p, "sha256"), int(pint(p, "offset")), int(pint(p, "length")))
		if err != nil {
			return nil, toRPC(err)
		}
		return map[string]any{"bytes_b64": base64.StdEncoding.EncodeToString(b), "eof": eof, "total_size": total}, nil

	default:
		return unknownMethod(req.Method)
	}
}

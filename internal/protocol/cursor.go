package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
)

// JSONLCursor scans only new records in an append-only event log. It keeps a
// byte offset rather than retaining the history, and retries an incomplete final
// record on the next scan. Replacement or truncation restarts from the beginning.
// A cursor belongs to one path and must not be used concurrently.
type JSONLCursor struct {
	offset int64
	info   os.FileInfo
	buffer []byte
}

// Scan visits new valid events in file order until visit returns false. Missing
// logs are treated as empty. Malformed complete lines are skipped like ReadJSONL.
func (c *JSONLCursor) Scan(path string, visit func(Event) bool) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		c.offset, c.info = 0, nil
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if c.info == nil || !os.SameFile(c.info, info) || info.Size() < c.offset {
		c.offset = 0
	}
	c.info = info
	if info.Size() == c.offset {
		return nil
	}
	if c.buffer == nil {
		c.buffer = make([]byte, 64*1024)
	}
	// Limit the scan to this snapshot. An append racing with the scan will be
	// picked up next time, including any record whose write is still incomplete.
	scanner := bufio.NewScanner(io.NewSectionReader(file, c.offset, info.Size()-c.offset))
	scanner.Buffer(c.buffer, 4*1024*1024)
	scanner.Split(splitJSONLRecord)
	for scanner.Scan() {
		line := scanner.Bytes()
		var event Event
		err := json.Unmarshal(line, &event)
		if err != nil && line[len(line)-1] != '\n' {
			return nil // Leave the partial record at the current offset to retry.
		}
		c.offset += int64(len(line))
		if err == nil && !visit(event) {
			return nil
		}
	}
	return scanner.Err()
}

// Include the delimiter so byte offsets are exact for both LF and CRLF logs.
func splitJSONLRecord(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		return i + 1, data[:i+1], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

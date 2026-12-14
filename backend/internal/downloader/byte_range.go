package downloader

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
)

type byteRange struct{ Offset, Length int64 }

func parseByteRange(spec, uri string, previous SegmentInfo) (*byteRange, error) {
	size, offset, explicit := strings.Cut(spec, "@")
	length, err := strconv.ParseInt(size, 10, 64)
	if err != nil || length <= 0 {
		return nil, fmt.Errorf("invalid HLS byte range %q", spec)
	}
	var start int64
	if explicit {
		start, err = strconv.ParseInt(offset, 10, 64)
	} else if previous.Range != nil && previous.URL == uri {
		start = previous.Range.Offset + previous.Range.Length
	} else {
		return nil, fmt.Errorf("implicit HLS byte range requires a preceding range of the same resource")
	}
	if err != nil || start < 0 || start > math.MaxInt64-length {
		return nil, fmt.Errorf("invalid HLS byte range %q", spec)
	}
	return &byteRange{start, length}, nil
}

func (r *byteRange) bounds() string { return fmt.Sprintf("%d-%d", r.Offset, r.Offset+r.Length-1) }

func (r *byteRange) validateResponse(resp *http.Response) error {
	if r == nil {
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("unexpected segment HTTP status %d", resp.StatusCode)
		}
		return nil
	}
	bounds, total, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
	if !ok || !strings.EqualFold(bounds, "bytes "+r.bounds()) || resp.StatusCode != http.StatusPartialContent || (resp.ContentLength >= 0 && resp.ContentLength != r.Length) {
		return fmt.Errorf("invalid segment range response for bytes %s", r.bounds())
	}
	if total != "*" {
		n, err := strconv.ParseInt(total, 10, 64)
		if err != nil || n < r.Offset+r.Length {
			return fmt.Errorf("invalid segment resource size %q", total)
		}
	}
	return nil
}

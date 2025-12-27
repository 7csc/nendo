package utils

import (
	"io"
	"net/http"
)

type ProgressCallback func(current, total int64)

type ProgressTransport struct {
	Base       http.RoundTripper
	OnProgress ProgressCallback
}

func (t *ProgressTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.Base.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	if t.OnProgress != nil && resp.ContentLength > 0 {
		resp.Body = &proxyReadCloser{
			ReadCloser: resp.Body,
			total:      resp.ContentLength,
			onProgress: t.OnProgress,
		}
	}

	return resp, nil
}

type proxyReadCloser struct {
	io.ReadCloser
	total      int64
	current    int64
	onProgress ProgressCallback
}

func (p *proxyReadCloser) Read(b []byte) (int, error) {
	n, err := p.ReadCloser.Read(b)
	if n > 0 {
		p.current += int64(n)
		p.onProgress(p.current, p.total)
	}
	return n, err
}

func (p *proxyReadCloser) Close() error {
	return p.ReadCloser.Close()
}

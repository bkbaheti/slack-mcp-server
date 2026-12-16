package transport

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestUnitForUploadKeepsTransportAndLengthensTimeout(t *testing.T) {
	rt := http.DefaultTransport
	base := &http.Client{Transport: rt, Timeout: 30 * time.Second}
	up := ForUpload(base)
	assert.Equal(t, UploadTimeout, up.Timeout)
	assert.GreaterOrEqual(t, up.Timeout, 10*time.Minute, "a 25 MiB upload must fit")
	assert.Same(t, rt, up.Transport)
	assert.Equal(t, 30*time.Second, base.Timeout, "the normal client is unchanged")
}

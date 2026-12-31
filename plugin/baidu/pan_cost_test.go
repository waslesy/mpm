//go:build !no_baidu

package baidu

import (
	"crypto/md5"
	"fmt"
	"github.com/waslesy/mpm/core"
	"github.com/waslesy/mpm/internal/testutil"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Exercise the send stage with a streaming receiver, including durable checkpoints.
func TestPanSendCost(t *testing.T) {
	if os.Getenv("KILN_BENCH") != "1" {
		t.Skip("opt-in local transfer measurement")
	}
	dir := testutil.IsolateTransfers(t)
	t.Setenv("KILN_PAN_SERIAL", "0")
	const chunk = 32 << 20
	const size = chunk * 2
	f, err := os.Create(filepath.Join(dir, "input"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err = f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	h := md5.New()
	if _, err = io.Copy(h, io.NewSectionReader(f, 0, chunk)); err != nil {
		t.Fatal(err)
	}
	hash := fmt.Sprintf("%x", h.Sum(nil))
	b := mockPan(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("method") == "locateupload" {
			fmt.Fprint(w, `{"servers":[{"server":"https://up.pcs.baidu.com"}]}`)
			return
		}
		mr, e := r.MultipartReader()
		if e != nil {
			t.Error(e)
			return
		}
		part, e := mr.NextPart()
		if e != nil {
			t.Error(e)
			return
		}
		sum := md5.New()
		n, e := io.Copy(sum, part)
		if e != nil || n != chunk {
			t.Errorf("part %d: %v", n, e)
			return
		}
		if _, e = mr.NextPart(); e != io.EOF {
			t.Errorf("trailer: %v", e)
			return
		}
		fmt.Fprintf(w, `{"md5":"%x"}`, sum.Sum(nil))
	})
	for i := range 6 {
		state := core.UploadState{ID: "test", SHA: "m", Remaining: []int{0, 1}}
		runtime.GC()
		var a, z runtime.MemStats
		runtime.ReadMemStats(&a)
		start := time.Now()
		err = b.sendParts(f, size, "/apps/Kiln/x", filepath.Join(dir, "state"), &state, []string{hash, hash}, chunk, make([]byte, 128<<10))
		elapsed := time.Since(start)
		runtime.ReadMemStats(&z)
		if err != nil || len(state.Remaining) != 0 {
			t.Fatal(err, state.Remaining)
		}
		t.Logf("sample=%d ms=%.3f MiB/s=%.3f alloc_B=%d", i, elapsed.Seconds()*1000, 64/elapsed.Seconds(), z.TotalAlloc-a.TotalAlloc)
	}
}

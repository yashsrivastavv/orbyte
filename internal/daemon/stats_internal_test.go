package daemon

import "testing"

func TestTreeMemory(t *testing.T) {
	ps := []byte(`    1     0  9000
  100     1  2000
  101   100  1000
  102   101   500
  200     1  4000
  300     1  7000
`)
	st := treeMemory(ps, []int{100, 200, 999})
	if st.MemBytes != (2000+1000+500+4000)*1024 || st.Processes != 4 {
		t.Fatalf("%+v", st)
	}
}

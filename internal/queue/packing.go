package queue

const (
	packingWindow   = 16
	packingCapacity = 256
)

// packPeers solves bounded subset sum once the oldest Job is accounted for.
// It returns a selection only for a complete fill that strictly improves on FIFO admission in
// the same window. Small, fixed bounds keep the search independent of queue size.
func packPeers(peers []Decision, free int) (uint16, int) {
	if len(peers) < 2 || free < 1 || free > packingCapacity {
		return 0, 0
	}
	greedy := 0
	for _, peer := range peers {
		if peer.Tokens <= free-greedy {
			greedy += peer.Tokens
		}
	}
	if greedy == free {
		return 0, 0
	}
	var reachable [packingCapacity + 1]uint16
	for i, peer := range peers {
		// Descending capacities prevent the same Job being selected twice.
		for total := free; total >= peer.Tokens; total-- {
			prior := total - peer.Tokens
			if reachable[total] != 0 || (prior != 0 && reachable[prior] == 0) {
				continue
			}
			reachable[total] = reachable[prior] | (1 << i)
			if total == free {
				return reachable[free], free - greedy
			}
		}
	}
	return 0, 0
}

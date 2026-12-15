package ts

// slotKind tells how the packet of a slot relates to its PID.
type slotKind uint8

const (
	// slotNormal is a regular packet.
	slotNormal slotKind = iota
	// slotDuplicate is the legal repetition of the previous packet of the PID.
	slotDuplicate
	// slotUntrusted is a packet with a transport error or an invalid header.
	slotUntrusted
)

// slabSize is the number of slots allocated at once.
const slabSize = 1024

// slot is one output packet waiting in the queue.
type slot struct {
	data  [PacketSize]byte
	prev  *slot
	next  *slot
	unext *slot     // next slot of the same unit
	ps    *pidState // owner while the slot belongs to a selected PID
	final bool      // may be written once it reaches the head of the queue
	kind  slotKind
}

// queue is the list of output packets in stream order.
type queue struct {
	head *slot
	tail *slot
	free *slot
	n    int
}

// alloc returns an unlinked, zeroed slot.
func (q *queue) alloc() (s *slot) {
	if q.free == nil {
		slab := make([]slot, slabSize)
		for i := range slab {
			slab[i].next = q.free
			q.free = &slab[i]
		}
	}
	s = q.free
	q.free = s.next
	s.next = nil
	return
}

// pushBack links s at the end of the queue.
func (q *queue) pushBack(s *slot) {
	s.prev = q.tail
	if q.tail != nil {
		q.tail.next = s
	} else {
		q.head = s
	}
	q.tail = s
	q.n++
}

// insertBefore links s in front of at; a nil at appends to the queue.
func (q *queue) insertBefore(at *slot, s *slot) {
	if at == nil {
		q.pushBack(s)
		return
	}
	s.prev, s.next = at.prev, at
	if at.prev != nil {
		at.prev.next = s
	} else {
		q.head = s
	}
	at.prev = s
	q.n++
}

// insertAfter links s behind at; a nil at puts s at the head of the queue.
func (q *queue) insertAfter(at *slot, s *slot) {
	if at == nil {
		q.insertBefore(q.head, s)
		return
	}
	q.insertBefore(at.next, s)
}

// popFront unlinks the head of the queue and recycles it.
func (q *queue) popFront() {
	s := q.head
	q.head = s.next
	if q.head != nil {
		q.head.prev = nil
	} else {
		q.tail = nil
	}
	q.n--
	s.prev, s.unext, s.ps, s.final, s.kind = nil, nil, nil, false, slotNormal
	s.next = q.free
	q.free = s
}

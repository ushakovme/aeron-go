package atomic

// StoreInt64Release is a release store: earlier writes become visible before this one, but
// without the full barrier of atomic.StoreInt64 (XCHG on amd64). Used for the tail of an exclusive
// publication: there is a single writer, so the tail need not be advanced with an atomic add
// (LOCK XADD).
func StoreInt64Release(addr *int64, value int64) { storeInt64Release(addr, value) }

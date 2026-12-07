package term

import (
	"fmt"
	"sync"
	"testing"
	"unsafe"

	"github.com/lirm/aeron-go/aeron/atomic"
	"github.com/lirm/aeron-go/aeron/logbuffer"
	"github.com/lirm/aeron-go/aeron/util"
)

// Frame write comparison. Two independent changes against upstream aeron-go: the length write
// (two atomic stores, XCHG on amd64; one atomic store at the end; a release store) and the payload
// copy (the byte loop of the upstream util.Memcpy or memmove). patched is the current code.
// The load is modelled on a cluster service handling a request: "processing", a reply to the
// client (2 MB term, ~100 B), "processing" again, an event to the Archive (4 MB term, ~250 B).
// Each publication is read and cleaned by a consumer on its own goroutine, like the driver. The
// cost of the write is the difference from workOnly.
//
//	go test -run '^$' -bench AppendWithConsumer -count 8 ./aeron/logbuffer/term/

// upstreamMemcpy is util.Memcpy of upstream aeron-go: one eighth of the length is copied by words,
// the rest byte by byte.
func upstreamMemcpy(dest uintptr, src uintptr, length int32) {
	var i int32
	i8 := length >> 3
	for ; i < i8; i += 8 {
		*(*uint64)(unsafe.Pointer(dest + uintptr(i))) = *(*uint64)(unsafe.Pointer(src + uintptr(i)))
	}
	i4 := (length - i) >> 2
	for ; i < i4; i += 4 {
		*(*uint32)(unsafe.Pointer(dest + uintptr(i))) = *(*uint32)(unsafe.Pointer(src + uintptr(i)))
	}
	for ; i < length; i++ {
		*(*int8)(unsafe.Pointer(dest + uintptr(i))) = *(*int8)(unsafe.Pointer(src + uintptr(i)))
	}
}

// referenceAppendUnfragmentedMessage2 is AppendUnfragmentedMessage2 with a choice of length writes
// (firstOrdered: -length in the header; lastOrdered: the final length atomically, otherwise a
// release store) and of the copy (upstreamCopy: the byte loop of the upstream util.Memcpy).
func referenceAppendUnfragmentedMessage2(appender *Appender,
	srcBufferOne *atomic.Buffer, srcOffsetOne int32, lengthOne int32,
	srcBufferTwo *atomic.Buffer, srcOffsetTwo int32, lengthTwo int32,
	firstOrdered bool, lastOrdered bool, upstreamCopy bool,
) (resultingOffset int64, termID int32) {
	frameLength := lengthOne + lengthTwo + logbuffer.DataFrameHeader.Length
	alignedLength := util.AlignInt32(frameLength, logbuffer.FrameAlignment)
	rawTail := appender.getAndAddRawTail(alignedLength)
	termLength := appender.termBuffer.Capacity()

	termID = logbuffer.TermID(rawTail)
	termOffset := rawTail & 0xFFFFFFFF
	resultingOffset = termOffset + int64(alignedLength)
	if resultingOffset > int64(termLength) {
		return handleEndOfLogCondition(termID, appender.termBuffer, int32(termOffset),
			&appender.headerWriter, termLength), termID
	}
	offset := int32(termOffset)
	dataOffset := offset + logbuffer.DataFrameHeader.Length
	appender.headerWriter.write(appender.termBuffer, offset, frameLength, termID)
	if firstOrdered {
		appender.termBuffer.PutInt32Ordered(offset, -frameLength)
	}
	if upstreamCopy {
		termPointer := uintptr(appender.termBuffer.Ptr())
		upstreamMemcpy(termPointer+uintptr(dataOffset), uintptr(srcBufferOne.Ptr())+uintptr(srcOffsetOne), lengthOne)
		upstreamMemcpy(termPointer+uintptr(dataOffset+lengthOne), uintptr(srcBufferTwo.Ptr())+uintptr(srcOffsetTwo), lengthTwo)
	} else {
		appender.termBuffer.PutBytes(dataOffset, srcBufferOne, srcOffsetOne, lengthOne)
		appender.termBuffer.PutBytes(dataOffset+lengthOne, srcBufferTwo, srcOffsetTwo, lengthTwo)
	}
	reservedValue := DefaultReservedValueSupplier(appender.termBuffer, offset, frameLength)
	appender.termBuffer.PutInt64(offset+logbuffer.DataFrameHeader.ReservedValueFieldOffset, reservedValue)
	if lastOrdered {
		appender.termBuffer.PutInt32Ordered(offset, frameLength)
	} else {
		logbuffer.SetFrameLength(appender.termBuffer, offset, frameLength)
	}
	return resultingOffset, termID
}

type benchmarkAppend func(appender *Appender, one *atomic.Buffer, lengthOne int32,
	two *atomic.Buffer, lengthTwo int32) (int64, int32)

func referenceVariant(firstOrdered, lastOrdered, upstreamCopy bool) benchmarkAppend {
	return func(appender *Appender, one *atomic.Buffer, lengthOne int32, two *atomic.Buffer, lengthTwo int32) (int64, int32) {
		return referenceAppendUnfragmentedMessage2(appender, one, 0, lengthOne, two, 0, lengthTwo,
			firstOrdered, lastOrdered, upstreamCopy)
	}
}

var benchmarkVariants = []struct {
	name      string
	append    benchmarkAppend
	exclusive bool // appenders in single-writer mode (exclusive publication)
}{
	{"upstream", referenceVariant(true, true, true), false},
	{"upstreamCopy/release", referenceVariant(false, false, true), false},
	{"memmove/twoOrdered", referenceVariant(true, true, false), false},
	{"memmove/oneOrdered", referenceVariant(false, true, false), false},
	{"patched", patchedAppend, false},
	{"patched/exclusive", patchedAppend, true},
}

func patchedAppend(appender *Appender, one *atomic.Buffer, lengthOne int32, two *atomic.Buffer, lengthTwo int32) (int64, int32) {
	return appender.AppendUnfragmentedMessage2(one, 0, lengthOne, two, 0, lengthTwo, DefaultReservedValueSupplier)
}

var benchmarkWorkState [16 << 10]uint64

// benchmarkWork imitates message processing: arithmetic and stores to its own state, so that the
// store buffer has something to drain.
func benchmarkWork(iterations int) {
	x := uint64(88172645463325252)
	for i := 0; i < iterations; i++ {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		benchmarkWorkState[x%uint64(len(benchmarkWorkState))] += x
	}
}

var benchmarkSink int64

func BenchmarkAppendWithConsumer(b *testing.B) {
	for _, iterations := range []int{100, 400} {
		b.Run(fmt.Sprintf("work=%d/workOnly", iterations), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				benchmarkWork(iterations)
				benchmarkWork(iterations)
			}
		})
		for _, variant := range benchmarkVariants {
			b.Run(fmt.Sprintf("work=%d/%s", iterations, variant.name), func(b *testing.B) {
				reply := newTestPublication(b, 2<<20)
				event := newTestPublication(b, 4<<20)
				if variant.exclusive {
					reply.setExclusive()
					event.setExclusive()
				}
				// The consumer touches every cache line of a frame, like a sender or a recorder.
				var sums [2]int64
				var consumers sync.WaitGroup
				for index, publication := range []*testPublication{reply, event} {
					consumers.Add(1)
					go func(index int, publication *testPublication) {
						defer consumers.Done()
						publication.consumer.run(func(buffer *atomic.Buffer, offset int32, length int32, header *logbuffer.Header) {
							for i := int32(0); i < length; i += 64 {
								sums[index] += int64(buffer.GetUInt8(offset + i))
							}
						})
					}(index, publication)
				}

				replyMessage := make([]byte, 100)
				eventMessage := make([]byte, 250)
				replyOne, replyTwo := atomic.MakeBuffer(replyMessage[:8]), atomic.MakeBuffer(replyMessage[8:])
				eventOne, eventTwo := atomic.MakeBuffer(eventMessage[:8]), atomic.MakeBuffer(eventMessage[8:])
				appendFrame := variant.append
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					benchmarkWork(iterations)
					reply.offer(alignedFrameLength(100), func(appender *Appender) (int64, int32) {
						return appendFrame(appender, replyOne, 8, replyTwo, 92)
					})
					benchmarkWork(iterations)
					event.offer(alignedFrameLength(250), func(appender *Appender) (int64, int32) {
						return appendFrame(appender, eventOne, 8, eventTwo, 242)
					})
				}
				b.StopTimer()
				reply.consumer.stop.Store(true)
				event.consumer.stop.Store(true)
				consumers.Wait()
				benchmarkSink += sums[0] + sums[1]
			})
		}
	}
}

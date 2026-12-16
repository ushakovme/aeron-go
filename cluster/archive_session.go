package cluster

import "github.com/lirm/aeron-go/aeron"

// snapshotArchive is what takeSnapshot needs of an archive session (*archive.Archive).
type snapshotArchive interface {
	AddRecordedPublication(channel string, stream int32) (*aeron.Publication, error)
	IsConnected() bool
	Close() error
}

// archiveSession keeps one archive session across snapshots: get opens it on first use and again
// after it lost its connection to the archive or drop was called; drop closes it.
type archiveSession struct {
	connect func() (snapshotArchive, error)
	arch    snapshotArchive
}

func (s *archiveSession) get() (snapshotArchive, error) {
	if s.arch != nil && s.arch.IsConnected() {
		return s.arch, nil
	}
	if s.arch != nil {
		logger.Warning("archive session of the snapshots is not connected, opening a new one")
		s.drop()
	}
	arch, err := s.connect()
	if err != nil {
		return nil, err
	}
	s.arch = arch
	return arch, nil
}

func (s *archiveSession) drop() {
	if s.arch == nil {
		return
	}
	if err := s.arch.Close(); err != nil {
		logger.Errorf("error closing archive connection: %v", err)
	}
	s.arch = nil
}

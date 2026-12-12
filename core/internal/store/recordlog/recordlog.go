package recordlog

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

var ErrRange = errors.New("invalid record range")

type Log struct {
	file   File
	ends   []int64
	failed error
}

type File interface {
	io.ReadWriteSeeker
	io.ReaderAt
	Truncate(int64) error
	Sync() error
}

func Open(file File, visit func(sequence uint64, raw []byte) error) (*Log, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("position record log: %w", err)
	}
	log := &Log{file: file}
	reader := bufio.NewReader(file)
	var end int64
	for {
		line, err := reader.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) != 0 {
				if err := file.Truncate(end); err != nil {
					return nil, fmt.Errorf("discard incomplete record: %w", err)
				}
			}
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read record log: %w", err)
		}
		if visit != nil {
			if err := visit(uint64(len(log.ends))+1, line[:len(line)-1]); err != nil {
				return nil, fmt.Errorf("visit record %d: %w", len(log.ends)+1, err)
			}
		}
		end += int64(len(line))
		log.ends = append(log.ends, end)
	}
	if _, err := file.Seek(end, io.SeekStart); err != nil {
		return nil, fmt.Errorf("position record log: %w", err)
	}
	return log, nil
}

func (l *Log) Count() uint64 {
	return uint64(len(l.ends))
}

func (l *Log) Prefix(through uint64) (*io.SectionReader, error) {
	if through > l.Count() {
		return nil, ErrRange
	}
	var end int64
	if through != 0 {
		end = l.ends[through-1]
	}
	return io.NewSectionReader(l.file, 0, end), nil
}

func (l *Log) Append(raw []byte) error {
	if l.failed != nil {
		return l.failed
	}
	records := [][]byte{raw}
	return l.publish(records, l.write(records))
}

func (l *Log) Err() error { return l.failed }

func (l *Log) WriteGroup(records [][]byte) func() error {
	err := l.failed
	if err == nil {
		err = l.write(records)
	}
	return func() error { return l.publish(records, err) }
}

func (l *Log) write(records [][]byte) error {
	size := len(records)
	for _, raw := range records {
		size += len(raw)
	}
	line := make([]byte, 0, size)
	for _, raw := range records {
		line = append(line, raw...)
		line = append(line, '\n')
	}
	n, err := l.file.Write(line)
	if err == nil && n != len(line) {
		err = io.ErrShortWrite
	}
	if err != nil {
		return fmt.Errorf("write record: %w", err)
	}
	if err := l.file.Sync(); err != nil {
		return fmt.Errorf("sync record: %w", err)
	}
	return nil
}

func (l *Log) publish(records [][]byte, err error) error {
	if err != nil {
		l.failed = err
		return err
	}
	var end int64
	if len(l.ends) != 0 {
		end = l.ends[len(l.ends)-1]
	}
	for _, raw := range records {
		end += int64(len(raw)) + 1
		l.ends = append(l.ends, end)
	}
	return nil
}

func (l *Log) Read(sequence uint64) ([]byte, error) {
	if sequence == 0 || sequence > l.Count() {
		return nil, ErrRange
	}
	var start int64
	if sequence > 1 {
		start = l.ends[sequence-2]
	}
	line := make([]byte, l.ends[sequence-1]-start)
	if _, err := l.file.ReadAt(line, start); err != nil {
		return nil, fmt.Errorf("read record %d: %w", sequence, err)
	}
	return line[:len(line)-1], nil
}

func (l *Log) Scan(after, through uint64, visit func(sequence uint64, raw []byte) error) error {
	if after > through || through > l.Count() {
		return ErrRange
	}
	for sequence := after + 1; sequence <= through; sequence++ {
		raw, err := l.Read(sequence)
		if err != nil {
			return err
		}
		if err := visit(sequence, raw); err != nil {
			return fmt.Errorf("visit record %d: %w", sequence, err)
		}
	}
	return nil
}

func (l *Log) Batch(after, through uint64, maxRecords, maxBytes int) ([][]byte, error) {
	if after > through || through > l.Count() || maxRecords <= 0 || maxBytes <= 0 {
		return nil, ErrRange
	}
	var records [][]byte
	remaining := int64(maxBytes)
	for sequence := after + 1; sequence <= through && len(records) < maxRecords; sequence++ {
		var start int64
		if sequence > 1 {
			start = l.ends[sequence-2]
		}
		size := l.ends[sequence-1] - start - 1
		if len(records) != 0 && size > remaining {
			break
		}
		raw, err := l.Read(sequence)
		if err != nil {
			return nil, err
		}
		records = append(records, raw)
		remaining -= size
		if remaining < 0 {
			break
		}
	}
	return records, nil
}

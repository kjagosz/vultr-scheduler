package boltstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kjagosz/vultr-scheduler/internal/domain"

	bolt "go.etcd.io/bbolt"
)

// BoltStore implements domain.Store using BoltDB.
type BoltStore struct {
	db *bolt.DB
}

// Open opens or creates a BoltDB at path and ensures the schedules bucket exists.
func Open(path string) (*BoltStore, error) {
	db, err := bolt.Open(path, 0600, &bolt.Options{})
	if err != nil {
		return nil, fmt.Errorf("open bolt: %w", err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		_, e := tx.CreateBucketIfNotExists([]byte(domain.SchedulesBucket))
		return e
	}); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init bucket: %w", err)
	}
	return &BoltStore{db: db}, nil
}

func (s *BoltStore) Close() error { return s.db.Close() }

func (s *BoltStore) Save(ctx context.Context, sch domain.Schedule) error {
	data, err := json.Marshal(sch)
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(domain.SchedulesBucket))
		if sch.InstanceID == "" {
			return errors.New("missing InstanceID")
		}
		return b.Put([]byte(sch.InstanceID), data)
	})
}

func (s *BoltStore) Get(ctx context.Context, id string) (domain.Schedule, error) {
	var sch domain.Schedule
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(domain.SchedulesBucket))
		v := b.Get([]byte(id))
		if v == nil {
			return errors.New("not found")
		}
		return json.Unmarshal(v, &sch)
	})
	return sch, err
}

func (s *BoltStore) Delete(ctx context.Context, id string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(domain.SchedulesBucket))
		return b.Delete([]byte(id))
	})
}

func (s *BoltStore) ListAll(ctx context.Context) ([]domain.Schedule, error) {
	res := make([]domain.Schedule, 0, 64)
	err := s.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(domain.SchedulesBucket))
		return b.ForEach(func(k, v []byte) error {
			var sch domain.Schedule
			if err := json.Unmarshal(v, &sch); err != nil {
				return nil // skip invalid entries silently, parity with existing
			}
			res = append(res, sch)
			return nil
		})
	})
	return res, err
}

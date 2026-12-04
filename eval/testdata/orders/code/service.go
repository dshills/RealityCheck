package orders

import (
	"errors"
	"fmt"
	"time"
)

// ErrShipped reports an order that can no longer be cancelled.
var ErrShipped = errors.New("order already shipped")

// Service is the order service.
type Service struct {
	store *Store
	now   func() time.Time
	seq   int
}

// NewService returns a service backed by store.
func NewService(store *Store) *Service {
	return &Service{store: store, now: time.Now}
}

// PlaceOrder creates an order for a customer.
func (svc *Service) PlaceOrder(customerID string, items []LineItem) (Order, error) {
	if customerID == "" || len(items) == 0 {
		return Order{}, errors.New("customer and items are required")
	}
	svc.seq++
	o := Order{ID: fmt.Sprintf("ord-%d", svc.seq), CustomerID: customerID, Items: items, Status: StatusPlaced, PlacedAt: svc.now()}
	svc.store.Create(o)
	return o, nil
}

// GetOrder returns an order by ID.
func (svc *Service) GetOrder(id string) (Order, error) {
	return svc.store.Get(id)
}

// CustomerOrders lists a customer's orders, newest first.
func (svc *Service) CustomerOrders(customerID string) []Order {
	return svc.store.ListByCustomer(customerID)
}

// MarkShipped records that an order has shipped.
func (svc *Service) MarkShipped(id string) error {
	o, err := svc.store.Get(id)
	if err != nil {
		return err
	}
	o.Status = StatusShipped
	return svc.store.Save(o)
}

// Cancel cancels an order that has not shipped. The order is kept.
func (svc *Service) Cancel(id string) error {
	o, err := svc.store.Get(id)
	if err != nil {
		return err
	}
	if o.Status == StatusShipped {
		return ErrShipped
	}
	o.Status = StatusCancelled
	return svc.store.Save(o)
}

package orders

import "time"

// Status is where an order is in its life.
type Status string

const (
	StatusPlaced    Status = "placed"
	StatusShipped   Status = "shipped"
	StatusCancelled Status = "cancelled"
)

// LineItem is one product on an order.
type LineItem struct {
	SKU            string
	Quantity       int
	UnitPriceCents int64
}

// Order is a customer's order.
type Order struct {
	ID         string
	CustomerID string
	Items      []LineItem
	Status     Status
	PlacedAt   time.Time
}

// Total returns the order total in integer cents.
func (o Order) Total() int64 {
	var cents int64
	for _, it := range o.Items {
		cents += int64(it.Quantity) * it.UnitPriceCents
	}
	return cents
}

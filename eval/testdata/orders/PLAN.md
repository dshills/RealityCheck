# Order Service Plan

## Phase 1 — Model

1. Define the Order, LineItem, and Status types. Line-item prices are integer cents.
2. Add Order.Total, which sums the line items in integer cents.

## Phase 2 — Storage

1. Implement an in-memory Store with Create, Get, ListByCustomer, and Save.

## Phase 3 — Service

1. Implement PlaceOrder, GetOrder, and CustomerOrders on Service.
2. Implement MarkShipped and Cancel. Cancel sets the status to cancelled and saves the order.

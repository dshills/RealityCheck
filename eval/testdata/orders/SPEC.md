# Order Service Spec

## Purpose

A small in-process order service for a shop. Customers place orders, staff mark them shipped, and an order can be cancelled until it ships.

## Requirements

- The service must create an order from a customer ID and a list of line items, and return the new order.
- The service must look up an order by its ID.
- The service must list a customer's orders, newest first.
- The service must mark an order as shipped.
- The service must cancel an order that has not shipped. Cancelling keeps the order and records its status as cancelled.
- Orders must never be deleted. Cancelled orders stay in the store for auditing.
- Prices and totals must be integer cents, never floating-point values.
- Orders are kept in memory in an order store.

## Out of scope

- Payments, refunds, and shipping labels are handled by other services.

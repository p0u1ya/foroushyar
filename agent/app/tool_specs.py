"""OpenAI-style function schemas and HTTP routes for every core tool.

The agent can only touch business data through these tools. Each tool maps to
one authenticated, rate-limited, logged and (for mutations) idempotent core
endpoint under /internal/tools.
"""
from __future__ import annotations

from typing import Any


def _fn(name: str, description: str, properties: dict[str, Any], required: list[str] | None = None) -> dict[str, Any]:
    return {
        "type": "function",
        "function": {
            "name": name,
            "description": description,
            "parameters": {
                "type": "object",
                "properties": properties,
                "required": required or [],
                "additionalProperties": False,
            },
        },
    }


TOOL_SPECS: list[dict[str, Any]] = [
    _fn(
        "get_business_info",
        "Return the business profile, agent tone, discount cap, working hours, delivery policy, canned replies, and the current Tehran date/time in Gregorian and Jalali. Call this before answering questions about hours, delivery or policies.",
        {},
    ),
    _fn(
        "search_catalog",
        "Semantic + lexical search over this business's active products and services. Returns exact DB prices, stock, duration and IDs. Call this before mentioning any product/service, price or stock.",
        {
            "query": {"type": "string", "description": "Search query in Persian. Translate Finglish/English queries to Persian. Empty query lists available items."},
            "kind": {"type": "string", "enum": ["product", "service"], "description": "Optional filter. Use 'service' for bookable services and 'product' for physical goods."},
            "limit": {"type": "integer", "minimum": 1, "maximum": 10},
        },
        ["query"],
    ),
    _fn(
        "get_catalog_item",
        "Fetch one active catalog item by ID with its exact current price and stock. Use when you need to re-check an item before adding or quoting.",
        {"item_id": {"type": "string", "description": "Catalog item UUID returned by search_catalog."}},
        ["item_id"],
    ),
    _fn(
        "get_cart",
        "Return the open cart for this conversation with line items, subtotal, any approved discount and exact totals. Read-only.",
        {},
    ),
    _fn(
        "add_to_cart",
        "Add a product to the conversation's open cart (merges quantity). Rejects services, archived items and quantities above current stock. Prices are always read from the database.",
        {
            "item_id": {"type": "string", "description": "Product ID from search_catalog."},
            "quantity": {"type": "integer", "minimum": 1, "maximum": 100},
        },
        ["item_id", "quantity"],
    ),
    _fn(
        "remove_from_cart",
        "Remove one product line from the open cart.",
        {"item_id": {"type": "string", "description": "Product ID to remove."}},
        ["item_id"],
    ),
    _fn(
        "place_order",
        "Convert the open cart into an order using current DB prices, reserving stock and applying only an owner-approved discount. Returns the exact order totals. Do not call twice.",
        {},
    ),
    _fn(
        "create_payment_link",
        "Create (or return the existing) payment link for an unpaid order. If order_id is omitted, the latest pending order of this conversation is used. Never invent or modify a payment URL.",
        {"order_id": {"type": "string", "description": "Order ID returned by place_order. Omit to resend the link for the latest pending order."}},
    ),
    _fn(
        "check_availability",
        "Return open appointment slots for a service on a date. Date accepts '', 'today', 'tomorrow', Gregorian YYYY-MM-DD, or Jalali YYYY/MM/DD. Only slots returned here may be offered.",
        {
            "service_id": {"type": "string", "description": "Service ID from search_catalog with kind='service'."},
            "date": {"type": "string", "description": "Requested day: '', 'today', 'tomorrow', YYYY-MM-DD, or Jalali YYYY/MM/DD."},
        },
        ["service_id"],
    ),
    _fn(
        "book_appointment",
        "Book one of the slots returned by check_availability. Fails if the slot is outside working hours or already taken. Only confirm a booking if this tool returns booked=true.",
        {
            "service_id": {"type": "string", "description": "Service ID."},
            "start_iso": {"type": "string", "description": "Exact start_iso of a slot returned by check_availability."},
        },
        ["service_id", "start_iso"],
    ),
    _fn(
        "get_my_appointments",
        "List this customer's upcoming booked appointments in the current conversation (appointment_id, service name, Jalali date/time, price). Call this before answering questions about the customer's bookings, and before cancel_appointment to get the appointment_id.",
        {},
    ),
    _fn(
        "cancel_appointment",
        "Cancel one of this customer's upcoming booked appointments using the appointment_id returned by get_my_appointments. Only say the appointment is cancelled when this tool returns cancelled=true; otherwise relay its message.",
        {"appointment_id": {"type": "string", "description": "appointment_id from get_my_appointments."}},
        ["appointment_id"],
    ),
    _fn(
        "request_discount",
        "Request a discount percentage. Within the owner-set cap it is approved immediately. Above the cap it becomes pending_approval: then you MUST NOT mention any percentage or the word discount, and MUST reply only with customer_safe_message until the owner approves in the panel.",
        {
            "percent": {"type": "integer", "minimum": 1, "maximum": 100},
            "reason": {"type": "string", "description": "Short reason for the request, in Persian."},
        },
        ["percent", "reason"],
    ),
    _fn(
        "set_delivery_info",
        "Save the recipient name, mobile phone and shipping address for the conversation's physical-goods order. Call this before place_order when the customer gives delivery details, or after place_order returns reason=missing_delivery_info. If it returns saved=false, ask the customer again for the missing or invalid field; never invent or correct a phone number or address yourself.",
        {
            "recipient_name": {"type": "string", "description": "Full name of the person receiving the order."},
            "phone": {"type": "string", "description": "Iranian mobile number as given by the customer (09xxxxxxxxx, Persian digits or +98 accepted)."},
            "city": {"type": "string", "description": "City, if the customer mentioned one."},
            "address": {"type": "string", "description": "Full street address including city, street and house number as given by the customer."},
        },
        ["recipient_name", "phone", "address"],
    ),
    _fn(
        "handoff_to_human",
        "Hand the conversation to a human operator, setting the conversation to human mode so the bot stops replying. Provide a complete Persian summary: customer intent, products/services discussed, quantities, budget/discount, and the next action needed.",
        {
            "reason": {"type": "string"},
            "summary": {"type": "string"},
        },
        ["reason", "summary"],
    ),
]

TOOL_NAMES = {t["function"]["name"] for t in TOOL_SPECS}

# (HTTP method, path relative to /internal/tools)
TOOL_ROUTES: dict[str, tuple[str, str]] = {
    "get_business_info": ("GET", "/business-info"),
    "search_catalog": ("POST", "/catalog/search"),
    "get_catalog_item": ("POST", "/catalog/get"),
    "get_cart": ("GET", "/cart"),
    "add_to_cart": ("POST", "/cart/add"),
    "remove_from_cart": ("POST", "/cart/remove"),
    "place_order": ("POST", "/orders"),
    "create_payment_link": ("POST", "/payments/link"),
    "check_availability": ("POST", "/availability/check"),
    "book_appointment": ("POST", "/appointments"),
    "get_my_appointments": ("POST", "/appointments/list"),
    "cancel_appointment": ("POST", "/appointments/cancel"),
    "request_discount": ("POST", "/discounts/request"),
    "set_delivery_info": ("POST", "/delivery-info"),
    "handoff_to_human": ("POST", "/handoff"),
}

ALLOWED_ARGS: dict[str, set[str]] = {
    "get_business_info": set(),
    "search_catalog": {"query", "kind", "limit"},
    "get_catalog_item": {"item_id"},
    "get_cart": set(),
    "add_to_cart": {"item_id", "quantity"},
    "remove_from_cart": {"item_id"},
    "place_order": set(),
    "create_payment_link": {"order_id"},
    "check_availability": {"service_id", "date"},
    "book_appointment": {"service_id", "start_iso"},
    "get_my_appointments": set(),
    "cancel_appointment": {"appointment_id"},
    "request_discount": {"percent", "reason"},
    "set_delivery_info": {"recipient_name", "phone", "city", "address"},
    "handoff_to_human": {"reason", "summary"},
}

REQUIRED_ARGS: dict[str, set[str]] = {
    "search_catalog": {"query"},
    "get_catalog_item": {"item_id"},
    "add_to_cart": {"item_id", "quantity"},
    "remove_from_cart": {"item_id"},
    "check_availability": {"service_id"},
    "book_appointment": {"service_id", "start_iso"},
    "cancel_appointment": {"appointment_id"},
    "request_discount": {"percent", "reason"},
    "set_delivery_info": {"recipient_name", "phone", "address"},
    "handoff_to_human": {"reason", "summary"},
}

INT_ARGS = {"limit", "quantity", "percent"}

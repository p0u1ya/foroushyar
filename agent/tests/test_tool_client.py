import json

import httpx

from app.tool_client import ToolClient


def make_client(handler):
    http = httpx.Client(transport=httpx.MockTransport(handler))
    return ToolClient("http://core.test", "tool-token-123", timeout=5.0, http_client=http)


def test_sanitizes_arguments_and_sends_bearer_token():
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["url"] = str(request.url)
        seen["auth"] = request.headers.get("authorization")
        seen["body"] = json.loads(request.content.decode("utf-8"))
        return httpx.Response(200, json={"ok": True, "data": {"items": []}})

    client = make_client(handler)
    env = client.call("search_catalog", {"query": " کرم ", "limit": "3", "kind": None, "evil": "x", "drop": 1})
    assert env == {"ok": True, "data": {"items": []}}
    assert seen["url"] == "http://core.test/internal/tools/catalog/search"
    assert seen["auth"] == "Bearer tool-token-123"
    assert seen["body"] == {"query": "کرم", "limit": 3}


def test_get_tool_uses_get_without_body():
    methods = []

    def handler(request: httpx.Request) -> httpx.Response:
        methods.append(request.method)
        return httpx.Response(200, json={"ok": True, "data": {"cart": {}}})

    client = make_client(handler)
    assert client.call("get_cart")["ok"] is True
    assert methods == ["GET"]


def test_bad_arguments_never_hit_the_network():
    calls = []

    def handler(request: httpx.Request) -> httpx.Response:  # pragma: no cover
        calls.append(request)
        return httpx.Response(200, json={"ok": True, "data": {}})

    client = make_client(handler)
    assert client.call("add_to_cart", {"item_id": "p1"})["error"]["code"] == "bad_arguments"
    assert client.call("add_to_cart", {"item_id": "p1", "quantity": "دو"})["error"]["code"] == "bad_arguments"
    assert client.call("add_to_cart", {"item_id": "p1", "quantity": True})["error"]["code"] == "bad_arguments"
    assert client.call("get_catalog_item", {})["error"]["code"] == "bad_arguments"
    assert calls == []


def test_unknown_tool_is_rejected():
    client = make_client(lambda request: httpx.Response(200, json={"ok": True, "data": {}}))
    env = client.call("drop_database", {})
    assert env["ok"] is False
    assert env["error"]["code"] == "unknown_tool"


def test_tool_error_envelope_is_passed_through():
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json={"ok": False, "error": {"code": "out_of_stock", "message": "موجودی کافی نیست"}})

    env = make_client(handler).call("add_to_cart", {"item_id": "p2", "quantity": 1})
    assert env == {"ok": False, "error": {"code": "out_of_stock", "message": "موجودی کافی نیست"}}


def test_core_run_events_are_lifted_out_of_tool_envelope():
    events = [{"type": "order_placed", "payload": {"order_id": "o1"}, "at": "2026-01-01T10:00:00Z"}]

    def ok_handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(200, json={"ok": True, "data": {"placed": True}, "events": events})

    env = make_client(ok_handler).call("place_order", {})
    assert env == {"ok": True, "data": {"placed": True}, "events": events}

    def err_handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(429, json={
            "ok": False,
            "error": {"code": "rate_limited", "message": "limit"},
            "events": [{"type": "tool_rate_limited", "payload": {}, "at": "2026-01-01T10:00:00Z"}],
        })

    err = make_client(err_handler).call("get_cart", {})
    assert err["ok"] is False and err["events"][0]["type"] == "tool_rate_limited"


def test_stream_events_posts_ordered_batch_and_reports_stored():
    seen = {}

    def handler(request: httpx.Request) -> httpx.Response:
        seen["path"] = request.url.path
        seen["auth"] = request.headers.get("authorization")
        seen["body"] = json.loads(request.content.decode("utf-8"))
        return httpx.Response(200, json={"ok": True, "data": {"stored": 2}})

    client = make_client(handler)
    batch = [
        {"seq": 0, "step": 1, "type": "decision", "tool_name": "", "payload": {"action": "tool_call"}, "at": "2026-01-01T10:00:00Z"},
        {"seq": 1, "step": 1, "type": "tool_call", "tool_name": "get_cart", "payload": {"ok": True}, "at": "2026-01-01T10:00:01Z"},
    ]
    assert client.stream_events(batch) == 2
    assert seen["path"] == "/internal/tools/run-events"
    assert seen["auth"] == "Bearer tool-token-123"
    assert seen["body"] == {"events": batch}
    assert client.stream_events([]) == 0


def test_stream_events_is_best_effort_on_errors():
    def timeout_handler(request: httpx.Request) -> httpx.Response:
        raise httpx.ReadTimeout("slow", request=request)

    def error_handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(500, json={"ok": False, "error": {"code": "internal_error", "message": "x"}})

    event = [{"seq": 0, "step": 1, "type": "decision", "payload": {}, "at": "2026-01-01T10:00:00Z"}]
    assert make_client(timeout_handler).stream_events(event) == 0
    assert make_client(error_handler).stream_events(event) == 0


def test_non_json_5xx_becomes_tool_unavailable():
    client = make_client(lambda request: httpx.Response(502, text="bad gateway"))
    env = client.call("get_cart")
    assert env["ok"] is False
    assert env["error"]["code"] == "tool_unavailable"


def test_timeout_becomes_tool_timeout():
    def handler(request: httpx.Request) -> httpx.Response:
        raise httpx.ReadTimeout("slow", request=request)

    env = make_client(handler).call("get_cart")
    assert env["ok"] is False
    assert env["error"]["code"] == "tool_timeout"


def test_empty_optional_strings_are_dropped_like_omitted_fields():
    seen = []

    def handler(request: httpx.Request) -> httpx.Response:
        seen.append((request.url.path, json.loads(request.content.decode("utf-8"))))
        return httpx.Response(200, json={"ok": True, "data": {"created": True}})

    client = make_client(handler)
    # {"order_id": ""} must behave exactly like omitting order_id.
    assert client.call("create_payment_link", {"order_id": ""})["ok"] is True
    assert client.call("create_payment_link", {"order_id": "  "})["ok"] is True
    assert client.call("search_catalog", {"query": "کرم", "kind": ""})["ok"] is True
    # An empty/omitted search query is valid: the core lists available items.
    assert client.call("search_catalog", {"query": ""})["ok"] is True
    assert client.call("search_catalog", {})["ok"] is True
    assert seen == [
        ("/internal/tools/payments/link", {}),
        ("/internal/tools/payments/link", {}),
        ("/internal/tools/catalog/search", {"query": "کرم"}),
        ("/internal/tools/catalog/search", {}),
        ("/internal/tools/catalog/search", {}),
    ]
    # A required empty string on another tool is still rejected before the network.
    env = client.call("get_catalog_item", {"item_id": ""})
    assert env["ok"] is False and env["error"]["code"] == "bad_arguments"

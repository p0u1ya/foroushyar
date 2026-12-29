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
    assert client.call("search_catalog", {})["error"]["code"] == "bad_arguments"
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

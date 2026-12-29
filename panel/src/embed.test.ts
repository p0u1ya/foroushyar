import { describe, expect, it } from "vitest";
import { webChatUrl, widgetSnippet } from "./embed";

describe("widgetSnippet", () => {
  it("builds the embed script tag", () => {
    expect(widgetSnippet("https://shop.example.com/", "web_abc123")).toBe(
      '<script src="https://shop.example.com/widget.js" data-foroushyar-key="web_abc123" async></script>',
    );
  });

  it("works with a relative base", () => {
    expect(widgetSnippet("", "web_abc123")).toBe('<script src="/widget.js" data-foroushyar-key="web_abc123" async></script>');
  });
});

describe("webChatUrl", () => {
  it("points at the public webchat config endpoint", () => {
    expect(webChatUrl("https://shop.example.com/", "web_abc")).toBe("https://shop.example.com/api/public/webchat/web_abc");
    expect(webChatUrl("", "web_abc")).toBe("/api/public/webchat/web_abc");
  });
});

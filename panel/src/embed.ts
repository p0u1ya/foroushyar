// Pure helpers for the embeddable web-chat snippet.
export function widgetSnippet(publicBaseUrl: string, key: string): string {
  const base = (publicBaseUrl || "").replace(/\/+$/, "");
  return `<script src="${base}/widget.js" data-foroushyar-key="${key}" async></script>`;
}

export function webChatUrl(publicBaseUrl: string, key: string): string {
  const base = (publicBaseUrl || "").replace(/\/+$/, "");
  return `${base}/api/public/webchat/${key}`;
}

from __future__ import annotations

from datetime import datetime, timezone
from typing import Any

from pydantic import BaseModel, ConfigDict, Field


class HistoryMessage(BaseModel):
    role: str
    content: str


class AgentSettings(BaseModel):
    model_config = ConfigDict(extra="ignore")

    business_name: str = "فروشگاه"
    tone: str = "friendly"
    discount_cap_percent: int = 0
    working_hours: dict[str, Any] = Field(default_factory=dict)
    delivery_policy: str = ""
    language: str = "fa"


class RunRequest(BaseModel):
    run_id: str
    tenant_id: str
    conversation_id: str
    message_id: str
    channel: str = "web"
    text: str
    history: list[HistoryMessage] = Field(default_factory=list)
    settings: AgentSettings = Field(default_factory=AgentSettings)
    tool_token: str


class Decision(BaseModel):
    step: int
    action: str
    detail: str = ""
    data: dict[str, Any] | None = None


class GuardViolation(BaseModel):
    rule: str
    detail: str


class ToolCallSummary(BaseModel):
    name: str
    arguments: dict[str, Any] = Field(default_factory=dict)
    ok: bool
    error: str = ""


class RunEvent(BaseModel):
    """One run-log event in logical execution order.

    The core persists this ordered trace as ``agent_events`` when the run
    completes, so event ids follow the agent's real step order instead of
    insertion time. ``at`` is the wall-clock time the step happened.
    """

    step: int = 0
    type: str
    tool_name: str = ""
    payload: dict[str, Any] = Field(default_factory=dict)
    at: datetime = Field(default_factory=lambda: datetime.now(timezone.utc))


class RunResponse(BaseModel):
    reply: str
    handoff: bool = False
    provider: str
    model: str
    decisions: list[Decision] = Field(default_factory=list)
    guard_violations: list[GuardViolation] = Field(default_factory=list)
    tool_calls: list[ToolCallSummary] = Field(default_factory=list)
    events: list[RunEvent] = Field(default_factory=list)
    usage: dict[str, float] = Field(default_factory=dict)


class STTResponse(BaseModel):
    text: str
    provider: str

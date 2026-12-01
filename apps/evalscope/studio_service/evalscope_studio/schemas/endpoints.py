"""External OpenAI-compatible endpoints (api.md §2) and the model list (§3)."""

from typing import Dict, List, Literal, Optional

from pydantic import Field

from .base import StudioModel, StudioRequest
from .common import ModelRef, ShortError
from .proxy import ProxyRoute, ProxySetting, ProxySettingRequest

KeyMode = Literal['saved', 'none', 'per_run']


class ModelsCache(StudioModel):
    models: List[str] = Field(default_factory=list)
    fetched_at: Optional[str] = None
    error: Optional[ShortError] = None


class Endpoint(StudioModel):
    id: str
    name: str
    base_url: str
    key_mode: KeyMode
    has_api_key: bool
    api_key_last4: Optional[str] = None
    headers: Dict[str, str] = Field(default_factory=dict)
    timeout: float
    models_cache: ModelsCache
    proxy: ProxySetting
    proxy_route: ProxyRoute
    created_at: str
    updated_at: str
    revision: int


class EndpointList(StudioModel):
    items: List[Endpoint]


class EndpointCreate(StudioRequest):
    name: str = Field(min_length=1, max_length=128)
    base_url: str = Field(min_length=1, max_length=2048)
    key_mode: KeyMode = 'saved'
    api_key: Optional[str] = Field(default=None, max_length=8192)
    headers: Dict[str, str] = Field(default_factory=dict)
    timeout: float = Field(default=60.0, gt=0, le=3600)
    proxy: ProxySettingRequest = Field(default_factory=ProxySettingRequest)


class EndpointUpdate(EndpointCreate):
    """PUT. With ``key_mode=saved``: ``api_key`` omitted = keep the stored key, a value = replace it, ``""`` = 400.
    Switching to ``none``/``per_run`` deletes the stored key (``api_key`` omitted or ``""``)."""

    revision: int = Field(ge=1)


class EndpointTestOptions(StudioRequest):
    """Body of ``POST /endpoints/{id}/test`` (all optional). ``api_key`` is only for per_run endpoints."""

    model: Optional[str] = None
    chat: bool = False
    api_key: Optional[str] = None


class EndpointTestUnsaved(EndpointCreate):
    """Body of ``POST /endpoints/test``: an unsaved endpoint plus the test options.

    ``endpoint_id``: an edited endpoint whose stored key the test uses when ``key_mode=saved`` and no
    ``api_key`` is given (only towards the stored ``base_url``'s scheme, host and port).
    """

    model: Optional[str] = None
    chat: bool = False
    endpoint_id: Optional[str] = None


class ModelsProbe(StudioModel):
    ok: bool
    status: Optional[int] = None
    latency_ms: Optional[int] = None
    models: List[str] = Field(default_factory=list)
    error: Optional[ShortError] = None


class ChatProbe(StudioModel):
    ok: bool
    status: Optional[int] = None
    latency_ms: Optional[int] = None
    model: str
    error: Optional[ShortError] = None


class EndpointTestResult(StudioModel):
    ok: bool
    models: ModelsProbe
    chat: Optional[ChatProbe] = None
    route: ProxyRoute


class ModelEntry(StudioModel):
    model: str
    ref: ModelRef


class ModelGroup(StudioModel):
    source: Literal['platform', 'endpoint']
    endpoint_id: Optional[str] = None
    name: str
    ok: bool
    error: Optional[ShortError] = None
    models: List[ModelEntry]


class ModelsResponse(StudioModel):
    groups: List[ModelGroup]
    fetched_at: str

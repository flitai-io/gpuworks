"""Per-endpoint proxy (api.md §2.1): the setting, the route requests take, the node's proxy variables."""

from typing import Literal, Optional

from pydantic import Field

from .base import StudioModel, StudioRequest

ProxyMode = Literal['node', 'custom', 'direct']
RouteReason = Literal['custom', 'node', 'node_unset', 'direct', 'no_proxy', 'platform']


class ProxySettingRequest(StudioRequest):
    """``proxy`` of an endpoint request. ``url`` only with ``mode=custom``; omitted there on PUT (or on
    ``POST /endpoints/test`` with ``endpoint_id``) = keep the stored URL and its credentials."""

    mode: ProxyMode = 'node'
    url: Optional[str] = Field(default=None, max_length=2048)
    no_proxy: str = Field(default='', max_length=4096)


class ProxySetting(StudioModel):
    """``Endpoint.proxy``: credentials in ``url`` are shown as ``***:***@``."""

    mode: ProxyMode
    url: Optional[str] = None
    has_credentials: bool = False
    no_proxy: str = ''


class ProxyRoute(StudioModel):
    """Where requests to an endpoint go right now: ``proxy`` null = directly."""

    proxy: Optional[str] = None
    reason: RouteReason
    env_var: Optional[str] = None


class NodeProxyVar(StudioModel):
    url: str
    env_var: str


class NodeProxy(StudioModel):
    """``/info.node_proxy``: the container's proxy variables (the node's, injected by the platform)."""

    http: Optional[NodeProxyVar] = None
    https: Optional[NodeProxyVar] = None
    all: Optional[NodeProxyVar] = None
    no_proxy: str = ''
    no_proxy_env_var: Optional[str] = None

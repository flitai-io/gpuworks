"""Shapes used by many resources: errors, model references."""

from typing import Annotated, Any, Dict, List, Literal, Optional, Union

from pydantic import Field

from .base import StudioModel


class ErrorDetail(StudioModel):
    path: Optional[str] = None
    message: str
    file: Optional[str] = None
    line: Optional[int] = None


class ErrorInfo(StudioModel):
    code: str
    message: str
    params: Dict[str, Any] = Field(default_factory=dict)
    details: List[ErrorDetail] = Field(default_factory=list)


class ApiError(StudioModel):
    """Body of every non-2xx response under /api/v1/studio (api.md §0.2)."""

    error: ErrorInfo


class ShortError(StudioModel):
    """``{"code", "message", "params"}``: an error reported inside a 200 body."""

    code: str
    message: str
    params: Dict[str, Any] = Field(default_factory=dict)


class PlatformModelRef(StudioModel):
    source: Literal['platform']
    model: str = Field(min_length=1)


class EndpointModelRef(StudioModel):
    source: Literal['endpoint']
    endpoint_id: str = Field(pattern=r'^ep_[a-z2-7]{10}$')
    model: str = Field(min_length=1)


#: The only shape that references a model in tasks, templates and judges (api.md §3).
ModelRef = Annotated[Union[PlatformModelRef, EndpointModelRef], Field(discriminator='source')]


def model_label(ref: Optional[Dict[str, Any]]) -> str:
    return (ref or {}).get('model') or ''

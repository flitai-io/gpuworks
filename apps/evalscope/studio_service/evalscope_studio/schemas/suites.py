"""Evaluation suites (api.md §6)."""

from typing import Any, Dict, List, Literal, Optional

from pydantic import Field, field_validator

from .base import LocalizedOrStr, LocalizedText, StudioModel, StudioRequest
from .spec import BenchmarkItem, SpecParams


def _check_params(value: Dict[str, Any]) -> Dict[str, Any]:
    SpecParams.model_validate(value)
    return value


class SuiteEstimate(StudioModel):
    samples: int


class Suite(StudioModel):
    id: str
    builtin: bool
    name: LocalizedText
    description: LocalizedText
    benchmarks: List[BenchmarkItem]
    params: Dict[str, Any]
    requires: List[Literal['sandbox', 'judge']]
    estimate: SuiteEstimate
    available: bool
    unavailable_reason: Optional[Literal['sandbox_unavailable', 'no_custom_benchmarks', 'dataset_offline']] = None
    revision: int


class SuiteList(StudioModel):
    items: List[Suite]


class SuiteCreate(StudioRequest):
    name: LocalizedOrStr
    description: LocalizedOrStr = ''
    benchmarks: List[BenchmarkItem] = Field(min_length=1)
    #: any subset of SpecParams (usually ``{"limit": 50}``)
    params: Dict[str, Any] = Field(default_factory=dict)

    @field_validator('params')
    @classmethod
    def _params(cls, value: Dict[str, Any]) -> Dict[str, Any]:
        return _check_params(value)


class SuiteUpdate(SuiteCreate):
    revision: int = Field(ge=1)

"""Base classes of the contract models.

Every request/response shape of the studio API is a subclass of :class:`StudioModel` in a module of
``evalscope_studio.schemas``; ``python -m evalscope_studio.schemas.export`` collects all of them
(no registration needed) into one JSON Schema document for the front end.
"""

from typing import Dict, Generic, List, Optional, TypeVar, Union

from pydantic import BaseModel, ConfigDict, Field, field_validator

T = TypeVar('T')


class StudioModel(BaseModel):
    """Strict by default: unknown keys are errors (the UI must not silently send typos).

    The exported schema describes what the API *returns*: every field is always present in a response,
    so fields with defaults are required there (``json_schema_serialization_defaults_required``).
    """

    model_config = ConfigDict(extra='forbid', populate_by_name=True, json_schema_serialization_defaults_required=True)


class StudioRequest(StudioModel):
    """A request body only: fields with defaults may be omitted, and the exported schema says so."""

    model_config = ConfigDict(json_schema_serialization_defaults_required=False)


class Page(StudioModel, Generic[T]):
    items: List[T]
    page: int
    page_size: int
    total: int


class LocalizedText(StudioModel):
    zh: str = ''
    en: str = ''


def localized(value: Union[str, Dict[str, str], 'LocalizedText', None]) -> Dict[str, str]:
    """A plain string or a partial ``{"zh"/"en"}`` -> both languages (the missing one copies the other)."""
    if value is None:
        return {'zh': '', 'en': ''}
    if isinstance(value, BaseModel):
        value = value.model_dump()
    if isinstance(value, str):
        return {'zh': value, 'en': value}
    zh, en = value.get('zh') or '', value.get('en') or ''
    return {'zh': zh or en, 'en': en or zh}


class LocalizedInput(StudioRequest):
    """Accepts ``"text"`` or ``{"zh": ..., "en": ...}`` (either key may be missing)."""

    zh: Optional[str] = None
    en: Optional[str] = None


LocalizedOrStr = Union[str, LocalizedInput]

__all__ = ['Field', 'LocalizedInput', 'LocalizedOrStr', 'LocalizedText', 'Page', 'StudioModel', 'StudioRequest',
           'field_validator',
           'localized']

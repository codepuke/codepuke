-- +goose Up
-- Projects carry their display order and a short role label, so lists show
-- how the family fits together (the library first, then what is built on
-- it, then the ports) instead of sorting by name. Docs carry a description
-- for search and link previews; cmd/codepuke sync-db fills it from the
-- manifest.
alter table projects
    add column position int not null default 0,
    add column role text not null default '';

alter table documents
    add column description text not null default '';

update projects p
set position    = v.position,
    role        = v.role,
    description = v.description
from (
    values
        ('gobspect', 1, 'library // go',
         'decode-only introspection for gob streams, no original types required'),
        ('gq', 2, 'cli // go',
         'jq-style command line for inspecting gob streams, built on gobspect'),
        ('gobspect-mcp', 3, 'mcp server // go',
         'mcp server exposing gob stream inspection as tool calls, built on gobspect'),
        ('gobts', 4, 'port // typescript',
         'encoding/gob for typescript: encoder and decoder, wire-compatible with go'),
        ('pygob', 5, 'port // python',
         'encoding/gob for python: encoder and decoder, wire-compatible with go'),
        ('gobdotnet', 6, 'port // c#',
         'encoding/gob for c#: encoder and decoder, wire-compatible with go')
) as v (slug, position, role, description)
where p.slug = v.slug;

-- +goose Down
update projects p
set description = v.description
from (
    values
        ('gq', 'jq-inspired cli for inspecting gob streams from the terminal'),
        ('gobspect-mcp', 'mcp server exposing gob stream inspection as structured tool calls'),
        ('gobts', 'typescript port of encoding/gob, wire-compatible both directions'),
        ('pygob', 'python port of encoding/gob, wire-compatible both directions'),
        ('gobdotnet', 'pure c# encoder and decoder for the gob wire format')
) as v (slug, description)
where p.slug = v.slug;

alter table documents
    drop column description;

alter table projects
    drop column role,
    drop column position;

-- One statement keeps tables, columns and keys in the same read snapshot.
SELECT json_group_array(json_object(
 'Name', t.name, 'Kind', t.type, 'Strict', t.strict, 'WithoutRowID', t.wr,
 'Definition', (SELECT sql FROM main.sqlite_schema WHERE name=t.name AND type=t.type),
 'Columns', json((SELECT json_group_array(json_object(
   'Name', name, 'SQLType', type, 'Required', "notnull", 'Default', dflt_value,
   'Position', pk, 'Hidden', hidden))
   FROM (SELECT * FROM pragma_table_xinfo(t.name,'main') ORDER BY cid))),
 'Indexes', json((SELECT json_group_array(json_object(
   'Name', i.name, 'Origin', i.origin, 'IsUnique', i."unique", 'Partial', i.partial,
   'Definition', (SELECT sql FROM main.sqlite_schema WHERE type='index' AND name=i.name),
   'Collations', json((SELECT json_group_array(coll)
      FROM (SELECT coll FROM pragma_index_xinfo(i.name,'main') WHERE "key" ORDER BY seqno))),
   'Columns', json((SELECT json_group_array(coalesce(name,''))
      FROM (SELECT name FROM pragma_index_xinfo(i.name,'main') WHERE "key" ORDER BY seqno)))))
   FROM (SELECT * FROM pragma_index_list(t.name,'main') ORDER BY name) i)),
 'References', json((SELECT json_group_array(json_object(
   'ID', id, 'Target', "table", 'Local', "from", 'Remote', "to",
   'OnUpdate', on_update, 'OnDelete', on_delete))
   FROM (SELECT * FROM pragma_foreign_key_list(t.name,'main') ORDER BY id,seq)))
))
FROM (SELECT name,type,strict,wr FROM pragma_table_list WHERE schema='main'
  AND type IN ('table','view') AND lower(name) NOT GLOB 'sqlite_*'
  AND name NOT IN ('schema_migrations','grail_metadata') ORDER BY name) t;

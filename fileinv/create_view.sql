DROP VIEW IF EXISTS v_files_formatted;

CREATE VIEW v_files_formatted AS
SELECT
    abs_path,
    name,
    extension,
    size_bytes,
    strftime('%Y%m%d%H%M%S', mod_time_unix, 'unixepoch')    AS mod_time_fmt,
    strftime('%Y%m%d%H%M%S', create_time_unix, 'unixepoch') AS create_time_fmt,
    checksum,
    checksum_algo,
    scan_run_id,
    strftime('%Y%m%d%H%M%S', indexed_at, 'unixepoch')       AS indexed_at_fmt
FROM files;

DROP VIEW IF EXISTS v_office_documents;

CREATE VIEW v_office_documents AS
SELECT
    abs_path,
    name,
    extension,
    size_bytes,
    mod_time_fmt,
    create_time_fmt,
    checksum,
    checksum_algo,
    scan_run_id,
    indexed_at_fmt
FROM v_files_formatted
WHERE extension IN (
    -- Text & tabular
    'txt', 'rtf', 'md', 'csv', 'tsv',
    -- PDF & fixed-layout documents
    'pdf', 'xps', 'epub',
    -- Microsoft Word
    'doc', 'docx', 'docm', 'dot', 'dotx', 'dotm',
    -- Microsoft Excel
    'xls', 'xlsx', 'xlsm', 'xlsb', 'xlt', 'xltx', 'xltm',
    -- Microsoft PowerPoint
    'ppt', 'pptx', 'pptm', 'pps', 'ppsx', 'pot', 'potx',
    -- Microsoft Visio, Publisher, OneNote, Access, Outlook
    'vsd', 'vsdx', 'pub', 'one', 'accdb', 'mdb', 'msg',
    -- OpenDocument (LibreOffice / OpenOffice ODF)
    'odt', 'ods', 'odp', 'odg', 'odf', 'odb',
    'ott', 'ots', 'otp', 'otg',
    'fodt', 'fods', 'fodp', 'fodg',
    -- Apple iWork
    'pages', 'numbers', 'key'
);

DROP VIEW IF EXISTS v_duplicate_files;

CREATE VIEW v_duplicate_files AS
WITH dup_groups AS (
    SELECT
        name,
        size_bytes,
        checksum,
        COUNT(*) AS duplicate_count
    FROM files
    WHERE checksum IS NOT NULL
    GROUP BY name, size_bytes, checksum
    HAVING COUNT(*) > 1
)
SELECT
    f.abs_path,
    f.name,
    f.extension,
    f.size_bytes,
    f.mod_time_fmt,
    f.create_time_fmt,
    f.checksum,
    f.checksum_algo,
    f.scan_run_id,
    f.indexed_at_fmt,
    d.duplicate_count
FROM v_files_formatted AS f
INNER JOIN dup_groups AS d
    ON f.name = d.name
   AND f.size_bytes = d.size_bytes
   AND f.checksum = d.checksum
ORDER BY f.size_bytes DESC, f.name, f.checksum, f.abs_path;

---
sidebar_position: 1
description: "Use the Baleia SQL workbench: tabs, autocomplete from your catalogs, saved queries, EXPLAIN, scripts and large results you can page through or export."
---

# SQL workbench

The workbench (**SQL** in the navigation rail) is where you write and run SQL:

- **Left sidebar:** your data sources (with a search over tables and columns) and your saved queries (the search box follows the tab: tables and columns, or saved queries by name or slug).
- **Middle:** the editor, with the results below it.
- **Right sidebar:** the **Inspector**, with the details of the selected table, and the optional [assistant](../assistant.md).

## Pick a target

Each tab runs against a **target**: an engine binding and, optionally, a schema ([concepts](../concepts.md#bindings)). Pick it in the target selector above the editor. A workspace can set a default target, used when a tab names none.

Workspace administrators can open **Workspace catalogs** from the data-source sidebar, or **Add catalog** when the explorer is empty. Search by catalog or connection name; each choice shows its provider icon (a generic catalog icon when the provider is unavailable) and connection when visible. **Add catalog** activates access when you manage both sides; **Request access** waits for catalog approval. Incoming offers can be approved in the same panel. Active access refreshes the explorer and target choices without reloading the page; running queries still requires an available engine. Workspace settings → **Catalogs** uses the same picker and also lets you revoke access.

## Write

- **Autocomplete** suggests what fits at the cursor (statement keywords, tables, columns, clause keywords) from the target catalog's stored metadata.
- **Join suggestions:** right after `JOIN <table> ON`, autocomplete offers whole join conditions. They come from joins your workspace has run before (with how often and when) and from foreign keys.
- **SQL reference:** the **SQL reference** tab of the Inspector lists the functions of the engine the tab runs on. Search it, filter by kind, and click a function to insert it at the cursor with the cursor inside its parentheses.
- **Format SQL** reformats the tab for the engine's dialect. When the SQL cannot be formatted (a syntax error, or the formatter could not load) it stays as typed and a message says which.
- **Transform** holds the two actions that rewrite the SQL for review: **Convert dialect** and **Optimize SQL** show the result next to your SQL and never change the editor.
- **Explain** shows the engine's plan for the selection, or for the statement at the cursor when nothing is selected, when the engine supports `EXPLAIN`. It takes one statement: a selection holding more than one is refused, and nothing runs.
- **Save** is the blue button: it shows **Save** for a new or edited document (with a mark for pending changes) and a subdued **Saved** when nothing has changed.
- **Display:** avatar → **Profile** → **Appearance and editor display** sets the color theme (**System**, **Light** or **Dark**), the editor's font size and tab size, and whether long lines wrap. **System** follows your operating system and changes with it, and the header and login switches change the same choice. These are kept in your browser, not your account, so another device keeps its own; changes apply at once without touching your text or undo history, and **Reset to defaults** forgets them.
- **Tabs** keep their SQL and target; open as many as you need.

### Details on hover

Hover a table or a column name in the editor, or put the cursor on it and press **Alt + I**, to see what the catalog stores about it: for a table its qualified name, kind, description, certification and when it last changed and was synced; for a column its table, type, nullability and description. **Open in Inspector** (or **Enter** while the details are open from the keyboard) shows the table in the Inspector; **Escape** closes them. Descriptions are Markdown, sanitized like everywhere else.

- **Stored metadata only:** nothing is sent to the engine. Details come from the catalog's last metadata sync, through the same cache as autocomplete, per workspace, catalog and engine binding. The hover waits a moment before it asks, and an answer that arrives after you moved on, edited the text or switched tab or target is dropped.
- **Names it resolves:** tables written plainly, quoted or qualified (with or without the catalog), an alias, `alias.column` and `table.column`, and a column with no qualifier when the statement has one `SELECT` and exactly one of its tables has that column.
- **Names it leaves alone:** anything a CTE, a subquery or a derived table, a repeated alias or a select-list alias could change; a column found in more than one table, or when a table of the statement is unknown to the catalog; functions, keywords, strings and comments.

## Run

| Action | Shortcut |
|---|---|
| Run the statement at the cursor, or the selection | ⌘/Ctrl + Enter |
| Run the whole tab as a script | ⌘/Ctrl + Shift + Enter |
| Explain | ⌘/Ctrl + E |
| Show table or column details | Alt + I |
| Format | Shift + Alt + F |
| Save / save as a copy | ⌘/Ctrl + S / ⌘/Ctrl + Shift + S |
| Quick open a saved query | ⌘/Ctrl + P |
| Command palette | ⌘/Ctrl + K |
| New tab / close tab | Alt + N / Alt + W |

A script runs its statements in order, in one engine session, and stops at the first error; the statements after it are marked skipped. Each statement gets its own result tab.

Statements run as written: a query can join tables from any catalog the engine can reach, and a script can create a table and write to it in the next statement. What a user may read or change is decided by the engine and the catalog manager. Baleia does not rewrite a query, with the two exceptions below; only the stored result is capped, by `BALEIA_RESULT_MAX_ROWS` and `BALEIA_RESULT_MAX_BYTES`.

On Trino, a `CREATE VIEW` that names no security mode runs with `SECURITY INVOKER` added, and the history shows it that way. Trino would otherwise make the view `SECURITY DEFINER`, which runs its query as the owner without the reader's credentials, so nobody could read it through Baleia. An `INVOKER` view runs as each reader, and the catalog manager decides what that reader sees. A view that names `SECURITY DEFINER` is created as written, and cannot be read through Baleia.

On [SQE](../sqe.md#what-users-see) (experimental), short table names are completed with the tab's catalog and schema before the statement is sent, and `USE` and `SET CATALOG` change the current tab only.

With [workload management](workload.md) on, a run may wait in its engine's queue before it starts. The run panel then shows *Queued*, its position and the expected wait, and the run can be cancelled while it waits.

## Parameters

Write `:name` where a value goes and the workbench shows an input for it: `WHERE d >= :start_date AND region = :region`. A name starts with a letter or `_`, then letters, digits and `_`, up to 63 characters, and may be used more than once. A parameter is a value: it cannot stand for a table, a column or any other identifier. A statement is a script's too: the inputs cover every parameter the run will send.

- **What is not a parameter:** `:` inside a string, a quoted identifier or a comment, a cast such as `x::date`, a slice such as `a[1:2]`, a path such as `doc:field`, and a colon with a space after it. `:1` is not a name.
- **Types:** text, number, boolean, date (`YYYY-MM-DD`) and timestamp (ISO 8601, with or without a zone; a zone is converted to UTC). A **NULL** switch on an input sends NULL. A text value may be empty; an empty number, date or timestamp is *required*.
- **Lists:** a parameter holds one value. Write `IN (:a, :b, :c)` for a few; there is no list-valued parameter.
- **How it runs:** the browser sends the names, types and values; the server checks each one against its type and writes it as a **typed literal for the target's dialect** (`DATE '2026-01-31'`, `CAST('2026-01-31' AS DATE)` on SQL Server, `toDate32(...)` on ClickHouse, and so on). Text is quoted by the dialect, so a quote, a backslash or a `;` stays inside the string; numbers, dates, timestamps and booleans must be well formed or the run stops. The browser never edits the SQL, and every engine is handled the same way: none needs bound parameters.
- **Missing or invalid values** stop the run before anything starts, and each input shows its own error. SQL without parameters runs as before.
- **Script, Explain, re-run:** one set of values serves every statement of a run, Explain included. A re-run repeats the statements of the earlier run, which already hold their values, so it needs none.
- **Saving:** a saved query keeps each parameter's name, type and an optional **default**, and they are part of its versions, restores and bundles. A value you typed is saved only when you tick **Keep as default** on its input, and never for a sensitive parameter; it is never put in a link or kept in the browser's drafts.
- **Sensitive:** mark a parameter *sensitive* and its input is masked and cannot have a default. This is about what Baleia keeps, not about the engine: the value is part of the SQL that runs, so the run's SQL in **History** shows it to whoever may see that run, exactly like a literal you typed yourself. Audit events never carry SQL or values. For a secret, keep it out of SQL and use a secret reference on the connection.
- **Elsewhere:** an API or agent run sends `parameters` with the SQL, and a `:name` without one is a `422` with a field error. A retriever runs its SQL as written and fills nothing in.

## Results

- **Paging:** results are stored, not held in the browser, so large results scroll page by page.
- **Sort, filter and find:** click a column header to sort (Shift-click adds another key), use **Filter** to keep the rows whose column passes a condition, and the search box to find text in any column shown. All three are applied by the server to the **whole stored result**, not just the pages loaded in the browser, and nothing runs again on the engine. Numbers are compared as numbers (exactly, decimals included), dates and timestamps as UTC moments, text byte by byte; a comparison with `NULL` is never true (use *is NULL*), and `NULL` sorts last in either direction. The active sort, filters and search show as chips that can be removed, and **Clear all** brings back the stored result. If the result was cut at its row limit, the view covers only the rows that were kept, and the page says so. A result still stored in the legacy stream format (written before results became seekable Arrow files) cannot be sorted or filtered; run the query again.
- **Columns and selection:** **Columns** hides, shows and pins columns (a search covers the columns shown). Shift with the arrow keys or a Shift-click selects a range of cells; **Copy selection** and **Copy with headers** copy it as tab-separated text.
- **Chart:** the **Table / Chart** switch above a result draws a bar, line, area or scatter chart, in the workbench, in Explore and in History. Baleia suggests a type from the columns (a date or timestamp on X makes a line, a text column a bar, two numbers a scatter) and you can change the type, the X axis, the values, a series column (up to 8 series, told apart by color, line style and marker) and, for bars, how values are aggregated (sum, average, count, minimum, maximum). A chart is drawn from the rows already in the browser, so changing it never runs the query again. It reads the **first 50,000 rows** of the result under the current sort and filters, draws at most 2,000 points (sampled evenly) and 40 categories, and the page says so above the chart whenever it left something out, including a result cut at its row limit, rows with an empty or non-numeric X or value, and integers or decimals too large to place exactly (the table keeps the exact value). A result without a numeric column or without a second column for the X axis explains why it cannot be charted. Each chart has a text description and a hidden table of its values for screen readers, and its code loads only when the Chart view is opened. Saving a chart as content is not available yet.
- **Export:** a result exports as CSV, TSV, JSON Lines or Arrow. Once rows are sorted, filtered or searched, the export bar asks whether to export the **current view** or the **original result**.
- **Who can read them:** only who ran the query. A run your agent made under your identity is yours, and an agent reads only the runs it made itself. Whoever else sees the run in History, a workspace owner or admin, gets its SQL, status and metrics, and a note in place of the rows. Every read is in the [audit trail](../operations.md#audit-trail) as `results.download`. When [data policies](../data-policies.md#stored-results) no longer do to you what they did when the query ran, the rows are no longer served: run the query again. Rows already on screen are removed as soon as a page, a sort or an export is refused.
- **Limits:** a statement's stored result is capped by `BALEIA_RESULT_MAX_ROWS` and `BALEIA_RESULT_MAX_BYTES` ([configuration](../configuration.md)).
- **Execution details:** the run panel's **Execution details** shows where the time went: Baleia's queue, the engine's queue, planning and execution. On Trino it adds CPU, peak memory, spilled bytes, input and output, the tables read and the query profile. Direct engines report duration and rows only.

  **Show stage performance** (Trino) reads where the time went inside a statement: a tree of its stages and a table of the same stages, with, for each stage and its operators, CPU, scheduled and blocked time, rows and data in and out, peak memory and spill. Stages that used most of the CPU, ran unevenly across tasks (the busiest task used at least three times the average) or spilled to disk are called out with the numbers behind them. Every value is a measurement of that run; estimates are never mixed in, and nothing is executed to show it (`EXPLAIN ANALYZE` is not used). It reads the statistics the coordinator keeps, never a plan, a predicate or a literal, and it follows the visibility of the execution. Baleia stores none of it: the coordinator forgets a finished query after `query.min-expire-age` or `query.max-history`, and then the page says the run is no longer kept. An engine that reports no stages keeps the view above. The tree moves with the arrow keys, Home and End; a plan is limited to 200 stages and 25 operators per stage, and says when it was cut.

## Save and share

A saved query lives in a [space](../concepts.md#spaces-and-content) and keeps its target. Every save adds a version: open the history to compare versions or restore one. Deleted queries go to the trash (**Content → Trash**) and can be restored.

When someone else saved the same query since you opened it, Baleia shows the conflict instead of overwriting their change.

### Save as view

**Save as view** (next to **Save**, and in the command palette) turns the query at the cursor, or the selection, into a database view in the engine you are on. It is separate from **Save**: Save keeps the query in Baleia, this creates an object in the engine.

1. Choose the schema and a name. Baleia writes the `CREATE VIEW` for the engine, quoting the names, and shows it to you. On Trino the view is `SECURITY INVOKER`, so it reads with the access of whoever queries it.
2. Read the SQL, then **Create view**. Nothing runs before this. It runs as an ordinary query with your own access, so the engine and the catalog manager decide whether you may create it, and the run appears in [History](#history).
3. When it finishes, the dialog says the view was created. It shows in the data explorer after the next metadata sync.

Only one `SELECT` query is accepted; a script, or a statement that is not a query, is refused. An existing object is never replaced by default: if the name is taken, the engine refuses and nothing changes. To replace a view, tick **Replace the view if it already exists**; Baleia then asks for a separate confirmation that lists what it costs (the old definition is overwritten, everything that reads the view uses the new query, and Baleia does not keep the old definition). An engine that has no views, or cannot replace one, says so instead of offering the action.

### Favorites

The star next to a saved query (in the sidebar, the editor toolbar, or a space's content list) and next to a table (in the data explorer's table header) marks it as a favorite. Favorites are yours: they belong to you and to the workspace you are in, are kept by the server (so they follow you across browsers), and a workspace keeps up to 100 favorites per person. A favorite points at the item, not at a copy: if the item is deleted, or you lose access to it, it quietly drops out instead of showing a name you can no longer open.

Starred saved queries are pinned in a **Starred** section at the top of the editor's sidebar, so they stay one click away while you work, and the **Starred** filter on **Content** lists them on their own. Starred tables appear on the data explorer's landing, above **Popular in this workspace**, with their full catalog, namespace and table name. Open a favorite to return to it, or click its star again to remove it. The SQL editor is the first entry in the navigation rail and opens when you visit `/` after setup.

## History

**SQL → History** lists your executions in the workspace; the workspace owner and administrators see everyone's: the SQL, the status, the statistics and the plan, but **not the result rows** of runs that are not theirs, nor the engine's error message, which can quote data values (they get the error code and position). You can search it by SQL and filter it by status, time and workload class. From there you can:

- open an execution's statements and its **Execution details**
- **Open in editor** to run it again
- cancel one that is still running or queued: the statement running now is stopped on the engine, and statements that already finished keep their results

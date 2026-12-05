---
sidebar_position: 3
description: "Describe a table once as a semantic model and let anyone explore its dimensions and metrics in Baleia, which compiles correct SQL for the engine."
---

# Explore, models and metrics

Baleia has a semantic layer: describe a table once as a **model**, and anyone can ask questions of it in **Explore** by clicking fields instead of writing SQL. Baleia compiles each question into SQL for the engine it runs on.

## Models

A model (**Explore → Models**) describes one table, or one SQL query in the engine's dialect, with:

- **Dimensions:** the columns you group and filter by. They are generated from the table's columns and can be renamed, or be SQL expressions. Time dimensions offer time grains (day, month, …).
- **Metrics:** aggregations such as a count, a sum or an average. A custom aggregate expression is possible, but it is not portable across engines; prefer an aggregation when one fits. Division is rendered safely: a zero denominator yields NULL.
- **Joins:** to other models, so a question can use fields from several of them.
- **A primary key:** the columns that identify a row.

The editor previews the SQL of a sample question once the model is saved. Models are [content](../concepts.md#spaces-and-content): they live in a space, keep a version history and can be restored from the trash. Deleting a model breaks the Explore links and saved explorations that use it.

## Explore

In **Explore**:

1. Pick a model on the left.
2. Click dimensions and metrics to build the question, and reorder them.
3. Add filters: dimension filters apply before aggregation (`WHERE`), metric filters after it (`HAVING`).
4. Run it, or open the SQL tab to read the compiled query, or **Open SQL in editor** to continue in the workbench.

### Filter values

Each filter takes typed values: a date field takes a date, an integer field a whole number (exact beyond 2^53), a boolean a choice. A list (`in`, `not in`) holds one value per chip, so a value may contain commas, spaces or be the empty string. Values are never split on commas.

**Suggest values** looks up the values a dimension has. It is a query like any other: it runs on the selected engine **with your own access** (row filters and column masks apply), follows the workload rules, appears in History and can be cancelled. Nothing runs until you click, and nothing is cached or shared between users.

- It reads up to 50 distinct values in order. If the field has more, it says so; you can type any other value.
- `NULL` is offered as its own choice and turns the filter into `is null` (or `is not null` for `not in` and `!=`).
- If the lookup fails or is cancelled, you can still type values.
- A timestamp without a time zone is sent as typed; a timestamp with a time zone is read as UTC.

The question is kept in the URL (`/explore?q=…`), so the link reproduces it for anyone who can see the model. **Save as saved query** stores it in a space.

## Metrics

**Content → Metrics** lists metrics: named aggregations over one table, rendered for whichever engine you run on. These are the first version of metrics; models supersede them. The model editor can migrate them: each table they use becomes a model, each metric keeps its slug, and nothing is deleted.

**Run preview** in the metric builder and on a metric's page runs the metric and shows the result, so a wrong column, filter or period shows up before you save. Nothing runs until you click.

- **It is an ordinary run.** It uses your own access, follows the [workload rules](workload.md), can be cancelled while it is prepared, queued or running, and appears in **History**.
- **It is limited.** It reads at most 100 rows. Without a grain you get one value; with a grain you get the first 100 periods as a table or a [chart](workbench.md#results), optionally between a start date and an end date (UTC, the end excluded).
- **It says what it ran.** Each result shows the engine, the filters, the grain and the time range it used.
- **It is not refreshed behind your back.** Changing the definition, the engine, the grain or the range marks the result **Out of date**; it keeps showing what ran until you run the preview again. A run still in flight when you edit finishes and is marked out of date too.
- **It tells the cases apart.** A value (including `0`), `NULL`, no rows, a cancelled run and a failed query each look different, and integers and decimals keep every digit.

Agents reach the same layer through the [MCP server](../mcp.md) (`list_models`, `describe_model`, `query_semantic`, `list_metrics`, `render_metric`).

<script lang="ts">
	// What a publish, a rollback or a comparison changes, catalog by catalog
	// (#1263): each policy added, removed or changed, with both sides of what
	// changed. Subjects are spelled with the names the directory knows.
	import { m } from '#lib/paraglide/messages.js';
	import Badge from '#lib/ui/Badge.svelte';
	import CodeBlock from '#lib/ui/patterns/CodeBlock.svelte';
	import PolicySummary from './PolicySummary.svelte';
	import { modeLabel, policyTitle, templateSummary } from './publishedLabels';
	import { plural } from '#lib/i18n/plural.js';
	import { subjectKey } from './policies';
	import type {
		DataPolicyChange,
		DataPolicyChanges,
		DataPolicyPublished,
		DataPolicySubject
	} from './api';
	import { subjectSummary, type Directory } from './directory';

	let {
		changes,
		directory,
		dialect = null
	}: {
		changes: DataPolicyChanges;
		directory: Directory;
		/** The CodeMirror base of the engine that enforces the policies. */
		dialect?: string | null;
	} = $props();

	const tones = { added: 'success', removed: 'danger', changed: 'warning' } as const;
	const labels = {
		added: () => m.governance_change_added(),
		removed: () => m.governance_change_removed(),
		changed: () => m.governance_change_changed()
	};

	const count = (change: DataPolicyChange['change']) =>
		changes.catalogs.reduce((n, c) => n + c.policies.filter((p) => p.change === change).length, 0);

	// Subjects are told apart by what they refer to, never by the name shown:
	// two people can share one.
	const identity = (subject: DataPolicySubject) =>
		`${subjectKey(subject)}|${(subject.except ?? []).map(subjectKey).sort().join(',')}`;
	// Who a policy gained and lost, by name. A name both lists show is followed by
	// the end of the id, so a change between two people of one name is not invisible.
	function subjectChanges(before: DataPolicyPublished, after: DataPolicyPublished) {
		const was = new Set(before.subjects.map(identity));
		const now = new Set(after.subjects.map(identity));
		const gained = after.subjects.filter((subject) => !was.has(identity(subject)));
		const lost = before.subjects.filter((subject) => !now.has(identity(subject)));
		const names = (list: DataPolicySubject[]) =>
			list.map((subject) => subjectSummary(subject, directory));
		const clash = new Set(names(gained).filter((name) => names(lost).includes(name)));
		const label = (subject: DataPolicySubject) => {
			const name = subjectSummary(subject, directory);
			return clash.has(name) ? `${name} (${subjectKey(subject).slice(-8)})` : name;
		};
		return { gained: gained.map(label), lost: lost.map(label) };
	}
</script>

{#if changes.catalogs.length === 0}
	<p class="text-[12px] text-text-muted" role="status">{m.governance_changes_none()}</p>
{:else}
	<p class="mb-2 text-[12px] text-text-muted" role="status">
		{[
			plural(count('added'), m.governance_changes_added_one, m.governance_changes_added_other),
			plural(
				count('changed'),
				m.governance_changes_changed_one,
				m.governance_changes_changed_other
			),
			plural(count('removed'), m.governance_changes_removed_one, m.governance_changes_removed_other)
		].join(' · ')}
	</p>
	<div class="flex flex-col gap-4">
		{#each changes.catalogs as catalog (catalog.catalog_id)}
			<section aria-labelledby={`changes-${catalog.catalog_id}`}>
				<h3 id={`changes-${catalog.catalog_id}`} class="text-[13px] font-semibold">
					{catalog.catalog_name ?? m.governance_change_catalog_deleted()}
				</h3>
				{#if catalog.names_from.length > 0 || catalog.names_to.length > 0}
					<p class="mt-1 text-[12px] text-text-muted">
						{m.governance_change_names({
							from: catalog.names_from.join(', '),
							to: catalog.names_to.join(', ')
						})}
					</p>
				{/if}
				<ul class="mt-2 flex flex-col gap-2">
					{#each catalog.policies as change, index (`${change.change}-${(change.after ?? change.before)?.schema}-${(change.after ?? change.before)?.table}-${(change.after ?? change.before)?.kind}-${(change.after ?? change.before)?.column}-${(change.after ?? change.before)?.name}-${index}`)}
						{@const policy = (change.after ?? change.before) as DataPolicyPublished}
						<li class="rounded-lg border border-border bg-bg-panel p-3">
							<div class="mb-2 flex flex-wrap items-center gap-2 text-[12px]">
								<Badge tone={tones[change.change]}>{labels[change.change]()}</Badge>
								<span class="font-medium">{policyTitle(policy)}</span>
								{#if policy.column}
									<span class="text-text-muted">
										{m.governance_change_column({ column: policy.column })}
									</span>
								{/if}
							</div>
							{#if change.change === 'changed' && change.before && change.after}
								{@const before = change.before}
								{@const after = change.after}
								<dl class="flex flex-col gap-2 text-[12px]">
									{#each change.fields as field (field)}
										{#if field === 'mode'}
											<div>
												<dt class="font-semibold text-text-muted">{m.governance_mode()}</dt>
												<dd>{modeLabel(before)} → {modeLabel(after)}</dd>
											</div>
										{:else if field === 'priority'}
											<div>
												<dt class="font-semibold text-text-muted">{m.governance_priority()}</dt>
												<dd>{before.priority} → {after.priority}</dd>
											</div>
										{:else if field === 'subjects'}
											{@const diff = subjectChanges(before, after)}
											<div>
												<dt class="font-semibold text-text-muted">{m.governance_subjects()}</dt>
												<dd class="flex flex-col gap-0.5">
													{#if diff.gained.length > 0}
														<span>
															{m.governance_change_subjects_added({
																names: diff.gained.join(', ')
															})}
														</span>
													{/if}
													{#if diff.lost.length > 0}
														<span>
															{m.governance_change_subjects_removed({
																names: diff.lost.join(', ')
															})}
														</span>
													{/if}
												</dd>
											</div>
										{:else if field === 'expression'}
											<div>
												<dt class="mb-1 font-semibold text-text-muted">
													{m.governance_expression()}
												</dt>
												<dd class="grid gap-2 md:grid-cols-2">
													<CodeBlock
														code={before.expression}
														language="sql"
														{dialect}
														label={`${m.governance_expression()}: ${m.governance_change_before()}`}
														maxHeight="160px"
													/>
													<CodeBlock
														code={after.expression}
														language="sql"
														{dialect}
														label={`${m.governance_expression()}: ${m.governance_change_after()}`}
														maxHeight="160px"
													/>
												</dd>
											</div>
										{:else if field === 'tag'}
											<div>
												<dt class="font-semibold text-text-muted">{m.governance_tag()}</dt>
												<dd>
													{before.tag
														? m.governance_columns_tagged({ tag: before.tag })
														: m.governance_columns_without_tags()} → {after.tag
														? m.governance_columns_tagged({ tag: after.tag })
														: m.governance_columns_without_tags()}
												</dd>
											</div>
										{:else if field === 'template'}
											<div>
												<dt class="font-semibold text-text-muted">
													{m.governance_template()}
												</dt>
												<dd>{templateSummary(before)} → {templateSummary(after)}</dd>
											</div>
										{/if}
									{/each}
								</dl>
							{:else}
								<PolicySummary {policy} {directory} {dialect} />
							{/if}
						</li>
					{/each}
				</ul>
			</section>
		{/each}
	</div>
{/if}

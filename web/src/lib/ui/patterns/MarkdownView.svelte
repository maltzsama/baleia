<script lang="ts" module>
	import DOMPurify from 'dompurify';

	// What marked's GFM output needs, and nothing else: no media, forms, SVG,
	// MathML, styles or scripts.
	const ALLOWED_TAGS = [
		'p',
		'br',
		'hr',
		'h1',
		'h2',
		'h3',
		'h4',
		'h5',
		'h6',
		'strong',
		'em',
		'del',
		's',
		'code',
		'pre',
		'blockquote',
		'ul',
		'ol',
		'li',
		'a',
		'table',
		'thead',
		'tbody',
		'tr',
		'th',
		'td',
		// GFM task-list checkboxes only; the hook below pins their attributes.
		'input'
	];
	const ALLOWED_ATTR = ['href', 'title', 'align', 'start', 'class', 'type', 'disabled', 'checked'];
	// http(s), mailto and relative or fragment references.
	const ALLOWED_URI = /^(?:(?:https?|mailto):|[^a-z]|[a-z][a-z0-9+.-]*(?:[^a-z0-9+.\-:]|$))/i;
	const CODE_LANGUAGE = /^language-[\w+#.-]+$/;

	let purifier: ReturnType<typeof DOMPurify> | undefined;

	// A dedicated instance, so the hooks never reach other users of DOMPurify.
	function markdownPurifier() {
		if (purifier) return purifier;
		const instance = DOMPurify(window);
		instance.addHook('afterSanitizeAttributes', (node) => {
			if (node instanceof HTMLAnchorElement && node.hasAttribute('href')) {
				if (node.getAttribute('href') !== '#' && !node.getAttribute('href')?.startsWith('#')) {
					node.setAttribute('target', '_blank');
					node.setAttribute('rel', 'noopener noreferrer');
				}
			}
			if (node instanceof HTMLInputElement) {
				if (node.getAttribute('type') !== 'checkbox') {
					node.remove();
					return;
				}
				for (const name of node.getAttributeNames()) {
					if (name !== 'type' && name !== 'checked') node.removeAttribute(name);
				}
				node.setAttribute('disabled', '');
			}
			const cls = node.getAttribute?.('class');
			if (cls !== null && cls !== undefined) {
				if (!(
					node instanceof HTMLElement &&
					node.localName === 'code' &&
					CODE_LANGUAGE.test(cls)
				)) {
					node.removeAttribute('class');
				}
			}
		});
		purifier = instance;
		return instance;
	}

	// marked leaves character references (&amp;, &#38;) in token fields as written,
	// so an & that starts one stays as is and every other & is escaped.
	function escapeHtml(value: string): string {
		return value
			.replace(/&(?!#?[a-zA-Z0-9]+;)/g, '&amp;')
			.replaceAll('<', '&lt;')
			.replaceAll('>', '&gt;')
			.replaceAll('"', '&quot;')
			.replaceAll("'", '&#39;');
	}
</script>

<script lang="ts">
	import { Marked, type Token, type Tokens } from 'marked';

	let { source }: { source: string } = $props();

	// An image inside a link label would nest an anchor in an anchor, and browsers
	// split those. Inside a link the image becomes its alt text (the source when
	// the alt is empty), so the outer link keeps its href and content.
	function imagesToText(tokens: Token[] | undefined): void {
		if (!tokens) return;
		tokens.forEach((token, index) => {
			if (token.type === 'image') {
				const image = token as Tokens.Image;
				const text = image.text || image.href;
				tokens[index] = { type: 'text', raw: image.raw, text: escapeHtml(text), escaped: true };
				return;
			}
			const children = (token as { tokens?: Token[] }).tokens;
			imagesToText(children);
			if (token.type === 'list') {
				for (const item of (token as Tokens.List).items) imagesToText(item.tokens);
			}
		});
	}

	const marked = new Marked({
		gfm: true,
		breaks: true,
		walkTokens(token) {
			if (token.type === 'link') imagesToText((token as Tokens.Link).tokens);
		},
		renderer: {
			// Remote images are never rendered: show the alt text as a link instead
			// (inside a link label, walkTokens has already turned them into text).
			// Links keep marked's own renderer; the sanitizer adds target and rel.
			image({ href, text }) {
				return `<a href="${escapeHtml(href)}">${escapeHtml(text || href)}</a>`;
			}
		}
	});

	const html = $derived.by(() => {
		if (typeof window === 'undefined') return '';
		const rendered = marked.parse(source, { async: false }) as string;
		return markdownPurifier().sanitize(rendered, {
			ALLOWED_TAGS,
			ALLOWED_ATTR,
			ALLOWED_URI_REGEXP: ALLOWED_URI,
			ALLOW_DATA_ATTR: false,
			ALLOW_ARIA_ATTR: false
		});
	});
</script>

<div class="markdown-body text-[13px] leading-[1.6] text-text-main">
	<!-- eslint-disable-next-line svelte/no-at-html-tags -- sanitized with DOMPurify -->
	{@html html}
</div>

<style>
	.markdown-body :global(h1),
	.markdown-body :global(h2),
	.markdown-body :global(h3) {
		font-weight: 600;
		margin: 0.8em 0 0.4em;
	}
	.markdown-body :global(p) {
		margin: 0.4em 0;
	}
	.markdown-body :global(ul),
	.markdown-body :global(ol) {
		margin: 0.4em 0;
		padding-left: 1.4em;
	}
	.markdown-body :global(code) {
		font-family: var(--font-mono);
		font-size: 0.92em;
		background: var(--color-bg-toolbar);
		border-radius: 3px;
		padding: 0.1em 0.3em;
	}
	.markdown-body :global(pre) {
		background: var(--color-bg-toolbar);
		border: 1px solid var(--color-border);
		border-radius: 6px;
		padding: 0.6em;
		overflow: auto;
	}
	.markdown-body :global(a) {
		color: var(--color-primary);
		text-decoration: underline;
	}
</style>

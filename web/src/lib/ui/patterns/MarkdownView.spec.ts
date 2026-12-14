import { render } from '@testing-library/svelte';
import { describe, expect, it } from 'vitest';
import MarkdownView from './MarkdownView.svelte';

function renderMd(source: string): HTMLElement {
	const { container } = render(MarkdownView, { source });
	return container.querySelector('.markdown-body') as HTMLElement;
}

describe('MarkdownView sanitizing', () => {
	it.each([
		['inline style', '<span style="background-image:url(https://x/c)">a</span>'],
		['video', '<video poster="https://x/p"></video>'],
		['svg image', '<svg><image href="https://x/s"/></svg>'],
		['input image', '<input type=image src="https://x/i">'],
		['styled link', '<a href="https://x" style="position:fixed;inset:0;z-index:9999">a</a>'],
		['form', '<form action="https://x"><input name=password type=password></form>'],
		['iframe', '<iframe src="https://x"></iframe>'],
		['data attribute', '<p data-x="1" id="a" onclick="f()">a</p>']
	])('drops %s', (_name, source) => {
		const root = renderMd(source);
		expect(root.querySelector('[style]')).toBeNull();
		expect(root.querySelector('form, video, svg, image, iframe, input')).toBeNull();
		expect(root.querySelector('[poster], [src], [action], [id], [onclick]')).toBeNull();
		expect(root.querySelector('[data-x]')).toBeNull();
	});

	it('keeps a quote in a title or href inside its attribute', () => {
		for (const source of [
			'[x](https://a "t\\" style=\\"position:fixed\\" x=\\"")',
			'[x](<https://a" style="position:fixed">)'
		]) {
			const root = renderMd(source);
			const a = root.querySelector('a') as HTMLAnchorElement;
			expect(a).not.toBeNull();
			expect(a.hasAttribute('style')).toBe(false);
			expect(a.hasAttribute('x')).toBe(false);
			expect([...a.getAttributeNames()].sort()).toEqual(
				['href', 'rel', 'target', ...(a.hasAttribute('title') ? ['title'] : [])].sort()
			);
		}
	});

	it('drops javascript: hrefs', () => {
		const root = renderMd('[click](javascript:alert(1))\n\n<a href="JaVaScript:alert(1)">b</a>');
		for (const a of root.querySelectorAll('a')) {
			expect(a.getAttribute('href') ?? '').not.toMatch(/javascript/i);
		}
	});

	it('opens normal links in a new tab', () => {
		const a = renderMd('[docs](https://example.com/a?b=1 "Title")').querySelector('a');
		expect(a?.getAttribute('href')).toBe('https://example.com/a?b=1');
		expect(a?.getAttribute('title')).toBe('Title');
		expect(a?.getAttribute('target')).toBe('_blank');
		expect(a?.getAttribute('rel')).toBe('noopener noreferrer');
		const mail = renderMd('[m](mailto:a@b.co)').querySelector('a');
		expect(mail?.getAttribute('href')).toBe('mailto:a@b.co');
	});

	it('renders an image as a link with its alt text', () => {
		const root = renderMd('![a "pic" <b>](https://example.com/p.png)');
		expect(root.querySelector('img')).toBeNull();
		const a = root.querySelector('a');
		expect(a?.getAttribute('href')).toBe('https://example.com/p.png');
		expect(a?.textContent).toBe('a "pic" <b>');
		expect(a?.getAttribute('target')).toBe('_blank');
		expect(a?.querySelector('b')).toBeNull();
	});

	it('keeps character references in an image link', () => {
		const root = renderMd('![A &amp; B](https://example.com/p?a=1&amp;b=2)');
		const a = root.querySelector('a');
		expect(a?.textContent).toBe('A & B');
		expect(a?.getAttribute('href')).toMatch(/a=1&b=2$/);
	});

	it('renders an image inside a link as the alt text of that link', () => {
		const root = renderMd('[![build](https://img.example/b.svg)](https://ci.example/run)');
		const anchors = root.querySelectorAll('a');
		expect(anchors).toHaveLength(1);
		expect(anchors[0].getAttribute('href')).toBe('https://ci.example/run');
		expect(anchors[0].textContent).toBe('build');
	});

	it('renders an image nested in emphasis inside a link as one anchor', () => {
		const root = renderMd('[**![x](https://i/x.png)**](https://l)');
		const anchors = root.querySelectorAll('a');
		expect(anchors).toHaveLength(1);
		expect(anchors[0].getAttribute('href')).toBe('https://l');
		expect(anchors[0].textContent).toBe('x');
	});

	it('escapes the alt text of an image inside a link and falls back to its source', () => {
		const root = renderMd('[![<b>&amp;](https://i/x.png) ![](https://i/y.png)](https://l)');
		const anchors = root.querySelectorAll('a');
		expect(anchors).toHaveLength(1);
		expect(anchors[0].querySelector('b')).toBeNull();
		expect(anchors[0].textContent).toBe('<b>& https://i/y.png');
	});

	it('keeps a quote in an image alt text or href inside its attribute', () => {
		const root = renderMd('![a" onclick="f()](<https://a" style="position:fixed">)');
		const a = root.querySelector('a') as HTMLAnchorElement;
		expect(a).not.toBeNull();
		expect(a.hasAttribute('onclick')).toBe(false);
		expect(a.hasAttribute('style')).toBe(false);
		expect([...a.getAttributeNames()].sort()).toEqual(['href', 'rel', 'target']);
	});

	it.each(['ed2k://file', 'web+foo:x', 'a1b:x'])('drops the href of %s', (href) => {
		const a = renderMd(`[x](${href})`).querySelector('a');
		expect(a?.hasAttribute('href') ?? false).toBe(false);
	});

	it.each([
		'https://example.com/a',
		'mailto:a@b.co',
		'./file',
		'../x',
		'/path',
		'?q=1',
		'#section',
		'docs/page',
		'file.md'
	])('keeps the href of %s', (href) => {
		const a = renderMd(`[x](${href})`).querySelector('a');
		expect(a?.getAttribute('href')).toBe(href);
	});

	it('still renders GFM', () => {
		const root = renderMd(
			[
				'# T',
				'',
				'| a | b |',
				'|:--|--:|',
				'| 1 | 2 |',
				'',
				'1. one',
				'2. two',
				'',
				'> quote',
				'',
				'~~gone~~ **b** *i*',
				'',
				'```sql',
				'select 1',
				'```',
				'',
				'line one',
				'line two'
			].join('\n')
		);
		expect(root.querySelector('h1')?.textContent).toBe('T');
		expect(root.querySelectorAll('table th')).toHaveLength(2);
		expect(root.querySelector('th')?.getAttribute('align')).toBe('left');
		expect(root.querySelectorAll('ol li')).toHaveLength(2);
		expect(root.querySelector('blockquote')).not.toBeNull();
		expect(root.querySelector('del')).not.toBeNull();
		expect(root.querySelector('pre code')?.className).toBe('language-sql');
		expect(root.querySelector('br')).not.toBeNull();
	});

	it('keeps task lists as disabled checkboxes only', () => {
		const root = renderMd(
			'- [x] done\n- [ ] todo\n\n<input type="checkbox" name="n" onclick="f()" form="f">'
		);
		const boxes = [...root.querySelectorAll('input')];
		expect(boxes.length).toBeGreaterThanOrEqual(2);
		for (const box of boxes) {
			expect(box.getAttribute('type')).toBe('checkbox');
			expect(box.hasAttribute('disabled')).toBe(true);
			expect(
				box.getAttributeNames().every((n) => ['type', 'disabled', 'checked'].includes(n))
			).toBe(true);
		}
		expect(boxes[0].hasAttribute('checked')).toBe(true);
	});

	it('limits class to the code language', () => {
		const root = renderMd(
			'<p class="x"><code class="language-go">a</code><code class="evil">b</code></p>'
		);
		expect(root.querySelector('p')?.hasAttribute('class')).toBe(false);
		const codes = root.querySelectorAll('code');
		expect(codes[0].className).toBe('language-go');
		expect(codes[1].hasAttribute('class')).toBe(false);
	});
});

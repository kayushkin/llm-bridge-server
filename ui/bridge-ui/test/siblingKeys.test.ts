import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { expect, it } from 'vitest'
import ts from 'typescript'

// Two siblings written out in JSX under one key are two children React cannot tell
// apart. When the key changes, as it does on a switch to another chat, React finds only
// the later of them among the old children and never removes the other: each switch left
// one more pill in the chat's header. A development build warns and a production build
// says nothing.

/** The key of each element that `expression` can draw in one child's place, by its text. */
function keysOf(node: ts.Node): string[] {
  if (ts.isJsxExpression(node)) return node.expression ? keysOf(node.expression) : []
  if (ts.isParenthesizedExpression(node)) return keysOf(node.expression)
  if (ts.isBinaryExpression(node)) return keysOf(node.right)
  // Only one side is drawn, so the two sides may share a key.
  if (ts.isConditionalExpression(node)) return [...new Set([...keysOf(node.whenTrue), ...keysOf(node.whenFalse)])]
  const opening = ts.isJsxElement(node) ? node.openingElement : ts.isJsxSelfClosingElement(node) ? node : null
  const key = opening?.attributes.properties.find((attribute) => ts.isJsxAttribute(attribute) && attribute.name.getText() === 'key')
  return key && ts.isJsxAttribute(key) && key.initializer ? [key.initializer.getText()] : []
}

function siblingsSharingAKey(fileName: string, text: string): string[] {
  const file = ts.createSourceFile(fileName, text, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX)
  const shared: string[] = []
  const visit = (node: ts.Node) => {
    if (ts.isJsxElement(node) || ts.isJsxFragment(node)) {
      const keys = node.children.flatMap(keysOf)
      for (const key of new Set(keys.filter((key, index) => keys.indexOf(key) !== index))) {
        shared.push(`${fileName}:${file.getLineAndCharacterOfPosition(node.getStart()).line + 1} ${key}`)
      }
    }
    ts.forEachChild(node, visit)
  }
  visit(file)
  return shared
}

it('finds siblings that share a key, and lets the two sides of a choice share one', () => {
  expect(siblingsSharingAKey('a.tsx', '<div><A key={id} /><b>x</b>{on && <B key={id} />}</div>')).toEqual(['a.tsx:1 {id}'])
  expect(siblingsSharingAKey('a.tsx', '<div><A key={`a:${id}`} /><B key={`b:${id}`} />{on ? <C key={id} /> : <D key={id} />}</div>')).toEqual([])
})

it('no two siblings in this package share a key', () => {
  const source = join(import.meta.dirname, '../src')
  const files = readdirSync(source, { recursive: true, encoding: 'utf8' }).filter((name) => name.endsWith('.tsx'))
  expect(files.length).toBeGreaterThan(50)
  expect(files.flatMap((name) => siblingsSharingAKey(name, readFileSync(join(source, name), 'utf8')))).toEqual([])
})

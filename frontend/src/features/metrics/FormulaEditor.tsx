import { useState } from 'react';
import { Plus, X } from 'lucide-react';
import { Button } from '@/components/ui/Button';
import { Input } from '@/components/ui/Input';
import { Select } from '@/components/ui/Select';
import { metricCaption, metrics } from './widgets';

const operands = Object.fromEntries(Object.keys(metrics).map((key) => [key, metricCaption(key)]));

const symbols = { add: '+', sub: '−', mul: '×', div: '÷' };
type Operator = keyof typeof symbols;
const operations: Record<Operator, string> = {
  add: 'Сложить', sub: 'Вычесть', mul: 'Умножить', div: 'Разделить',
};

export type FormulaNode =
  | { metric: string }
  | { value: number }
  | { op: Operator; left: FormulaNode; right: FormulaNode };

export function formatFormula(node: FormulaNode): string {
  if ('metric' in node) return operands[node.metric] ?? node.metric;
  if ('value' in node) return Number.isFinite(node.value) ? String(node.value).replace('.', ',') : '…';
  const operand = (child: FormulaNode) => {
    const label = formatFormula(child);
    return 'op' in child || ('value' in child && child.value < 0) ? `(${label})` : label;
  };
  return `${operand(node.left)} ${symbols[node.op]} ${operand(node.right)}`;
}

function measure(node: FormulaNode): { size: number; height: number } {
  if (!('op' in node)) return { size: 1, height: 1 };
  const left = measure(node.left);
  const right = measure(node.right);
  return { size: 1 + left.size + right.size, height: 1 + Math.max(left.height, right.height) };
}

function Constant({ value, path, onChange }: {
  value: number;
  path: string;
  onChange: (node: FormulaNode) => void;
}) {
  // Preserve temporary input like "-" or "0,". An invalid draft blocks preview and save.
  const [draft, setDraft] = useState<string | null>(null);
  const valid = Number.isFinite(value);
  return (
    <div className="min-w-0">
      <Input
        aria-label={`Число ${path}`}
        aria-invalid={!valid}
        inputMode="decimal"
        className="tabular-nums"
        value={draft ?? (valid ? formatFormula({ value }) : '')}
        onChange={(event) => {
          const next = event.target.value;
          const number = /^[+-]?(?:\d+[.,]?\d*|[.,]\d+)(?:e[+-]?\d+)?$/i.test(next.trim())
            ? Number(next.replace(',', '.'))
            : NaN;
          setDraft(next);
          onChange({ value: number });
        }}
        onBlur={() => { if (valid) setDraft(null); }}
      />
      {!valid && <p role="alert" className="mt-1 text-xs text-red-700">Введите число.</p>}
    </div>
  );
}

type EditorProps = { value: FormulaNode; onChange: (next: FormulaNode) => void };

function Expression({ value, onChange, depth, path, full }: EditorProps & {
  depth: number;
  path: string;
  full: boolean;
}) {
  const binary = 'op' in value;
  const canExpand = !full && depth + measure(value).height <= 8;
  const expand = (
    <Button
      variant="ghost"
      size="sm"
      className="px-1.5 text-blue-700 hover:bg-blue-50"
      disabled={!canExpand}
      title={canExpand ? 'Добавить операцию' : 'Максимум 8 уровней и 31 элемент'}
      aria-label={`Добавить операцию ${path}`}
      onClick={() => onChange({ op: 'add', left: value, right: { value: 1 } })}
    >
      <Plus className="size-4" aria-hidden />
      {depth === 1 && 'Добавить операцию'}
    </Button>
  );

  if (!binary) {
    const constant = 'value' in value;
    return (
      <div className="flex min-w-0 flex-wrap items-start gap-1.5">
        <div className="grid min-w-0 flex-1 basis-32">
          <Select
            aria-label={`Показатель ${path}`}
            value={constant ? 'constant' : value.metric}
            onChange={({ target }) => onChange(target.value === 'constant' ? { value: 1 } : { metric: target.value })}
          >
            {Object.entries(operands).map(([key, label]) => <option key={key} value={key}>{label}</option>)}
            <option value="constant">Число</option>
          </Select>
        </div>
        {constant && <div className="min-w-0 flex-1 basis-20"><Constant value={value.value} path={path} onChange={onChange} /></div>}
        {expand}
      </div>
    );
  }

  return (
    <div role="group" aria-label={`Выражение ${path}`} className="grid min-w-0 gap-1.5 border-l-2 border-blue-200 pl-1.5 sm:pl-2">
      <Expression path={`${path}.1`} depth={depth + 1} full={full} value={value.left} onChange={(left) => onChange({ ...value, left })} />
      <div className="flex min-w-0 flex-wrap items-center gap-1">
        <Select
          aria-label={`Действие ${path}`}
          className="h-8 border-blue-100 bg-blue-50 text-xs font-medium text-blue-800"
          value={value.op}
          onChange={({ target }) => onChange({ ...value, op: target.value as Operator })}
        >
          {Object.entries(operations).map(([key, label]) => (
            <option key={key} value={key}>{symbols[key as Operator]} {label}</option>
          ))}
        </Select>
        <Button
          variant="ghost"
          size="icon"
          className="size-8 hover:text-red-700"
          aria-label={`Удалить операцию ${path}, оставить левую часть`}
          title="Удалить операцию и правую часть"
          onClick={() => onChange(value.left)}
        >
          <X className="size-4" aria-hidden />
        </Button>
      </div>
      <Expression path={`${path}.2`} depth={depth + 1} full={full} value={value.right} onChange={(right) => onChange({ ...value, right })} />
      {depth === 1 && <div>{expand}</div>}
    </div>
  );
}

export function FormulaEditor({ value, onChange }: EditorProps) {
  const { size } = measure(value);
  return (
    <div className="grid min-w-0 gap-2">
      <Expression path="1" value={value} onChange={onChange} depth={1} full={size >= 31} />
      <p className="break-words rounded-lg bg-stone-100 px-3 py-2 text-sm font-medium text-stone-800" aria-live="polite">
        {formatFormula(value)}
      </p>
    </div>
  );
}

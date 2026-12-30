import { ArrowRight, Eraser, MessageCircleQuestionMark, Send, Square } from 'lucide-react';
import { useEffect, useRef, useState, type KeyboardEvent } from 'react';
import { Link } from 'react-router-dom';
import { queryAssistant } from '@/api/assistant';
import { getChat } from '@/api/chats';
import { ApiError } from '@/api/client';
import { Badge } from '@/components/ui/Badge';
import { Button } from '@/components/ui/Button';
import { Textarea } from '@/components/ui/Input';
import { EmptyState, ErrorState, LoadingState } from '@/components/ui/States';
import { useDevSession } from '@/context/DevSessionContext';
import { isConfirmedPersonalChat } from '@/lib/chatFilters';
import { cn } from '@/lib/utils';
import { chatStatusConfig, getStatusMeta } from '@/lib/statusConfig';
import type { AssistantChatCard } from '@/types/api';
import {
  assistantHistoryGeneration,
  assistantOwnerKey,
  clearAssistantHistory,
  limitExchanges,
  loadAssistantHistory,
  saveAssistantHistory,
  sourceChatIds,
  toAssistantTurns,
  type AssistantExchange,
} from './history';

const MAX_QUESTION_LENGTH = 2000;

// A colleague may have confirmed a tag or reassigned an account in another session.
// Recheck the cited conversations against the server before replaying any answer.
async function currentHistory(companyId: number, exchanges: AssistantExchange[], signal: AbortSignal) {
  const ids = [...new Set(exchanges.flatMap(sourceChatIds))];
  for (let i = 0; i < ids.length; i += 6) {
    const hidden = await Promise.all(ids.slice(i, i + 6).map(async (id) => {
      try {
        return isConfirmedPersonalChat(await getChat(companyId, id, signal)) ? id : null;
      } catch (error) {
        if (error instanceof ApiError && (error.status === 403 || error.status === 404)) return id;
        throw error;
      }
    }));
    const first = exchanges.findIndex((exchange) => sourceChatIds(exchange).some((id) => hidden.includes(id)));
    if (first >= 0) return exchanges.slice(0, first);
  }
  return exchanges;
}

function assistantErrorText(error: unknown): string {
  if (!(error instanceof ApiError)) return 'Не удалось получить ответ. Повторите попытку.';
  if (error.isTimeout) return 'Помощник не успел ответить. Повторите попытку или сузьте вопрос.';
  switch (error.status) {
    case 0:
      return 'Не удалось связаться с сервером. Проверьте подключение и повторите попытку.';
    case 400:
      return 'Сервер не принял вопрос. Измените его или очистите диалог.';
    case 403:
      return 'Недостаточно прав для этого запроса.';
    case 413:
      return 'Диалог стал слишком длинным для отправки. Очистите его и задайте вопрос снова.';
    case 502:
      return 'AI-провайдер вернул ошибку. Повторите попытку позже.';
    case 503:
      return 'AI-помощник не настроен на сервере. Обратитесь к администратору.';
    case 504:
      return 'Помощник не успел ответить. Повторите попытку или сузьте вопрос.';
    default:
      return 'Сервер не смог обработать вопрос. Повторите попытку позже.';
  }
}

function ChatCard({ chat }: { chat: AssistantChatCard }) {
  const name = chat.contact_name.trim() || `Чат #${chat.id}`;
  const status = getStatusMeta(chatStatusConfig, chat.status, 'Неизвестный статус');
  return (
    <li className="flex flex-col gap-3 rounded-xl border border-stone-200 bg-white p-4 sm:flex-row sm:items-center">
      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-2">
          <p className="min-w-0 text-sm font-medium text-stone-900 [overflow-wrap:anywhere]">{name}</p>
          <Badge className={status.className}>{status.label}</Badge>
        </div>
        {chat.reason && <p className="mt-1 text-xs leading-5 text-stone-500 [overflow-wrap:anywhere]">{chat.reason}</p>}
      </div>
      <Button asChild variant="secondary" size="sm" className="self-start sm:self-center">
        {/* The path is built from the id: `url` of the response is not trusted. */}
        <Link to={`/chats?view=split&chat_id=${chat.id}`} aria-label={`Перейти в чат: ${name}`}>
          Перейти в чат <ArrowRight className="size-4" aria-hidden="true" />
        </Link>
      </Button>
    </li>
  );
}

function FeedItem({ question, exchange }: { question: string; exchange?: AssistantExchange }) {
  return (
    <div className="mx-auto max-w-3xl space-y-3">
      <div className="flex justify-end">
        <div className="min-w-0 max-w-[88%] rounded-lg rounded-br-sm border border-blue-200 bg-blue-50 px-3 py-2 text-sm text-blue-950 sm:max-w-[78%]">
          <span className="sr-only">Ваш вопрос:</span>
          <p className="whitespace-pre-wrap leading-5 [overflow-wrap:anywhere]">{question}</p>
        </div>
      </div>
      {exchange && (
        <>
          <div className="flex justify-start">
            <div className="min-w-0 max-w-[88%] rounded-lg rounded-bl-sm border border-stone-200 bg-white px-3 py-2 text-sm text-stone-800 sm:max-w-[78%]">
              <span className="sr-only">Ответ помощника:</span>
              <p className="whitespace-pre-wrap leading-5 [overflow-wrap:anywhere]">{exchange.answer}</p>
            </div>
          </div>
          {exchange.chats.length > 0 && (
            <ul className="space-y-2" aria-label="Найденные чаты">
              {exchange.chats.map((chat) => <ChatCard key={chat.id} chat={chat} />)}
            </ul>
          )}
          {exchange.degraded && (
            <p className="text-xs leading-5 text-amber-700">Поиск работал в резервном режиме, часть сообщений могла не попасть в ответ</p>
          )}
          {exchange.history_truncated && (
            <p className="text-xs leading-5 text-amber-700">Часть ранней истории не учтена: диалог слишком длинный</p>
          )}
        </>
      )}
    </div>
  );
}

export function AssistantPage() {
  const { session, authUser } = useDevSession();
  const owner = assistantOwnerKey(authUser, session.companyId);
  // The key resets the dialog and aborts the running request when the user changes.
  return <AssistantDialog key={owner} owner={owner} companyId={session.companyId} />;
}

function AssistantDialog({ owner, companyId }: { owner: string; companyId: number }) {
  const [exchanges, setExchanges] = useState<AssistantExchange[]>([]);
  const [restore, setRestore] = useState<'checking' | 'failed' | 'ready'>(() =>
    loadAssistantHistory(owner).length ? 'checking' : 'ready',
  );
  const [draft, setDraft] = useState('');
  // A reply can depend on sources from earlier turns. After overflow it may
  // be displayed once, but must never be restored or sent as context.
  const [transientAnswer, setTransientAnswer] = useState<AssistantExchange | null>(null);
  // The question without an answer yet: it is being processed, or it failed and can be repeated.
  const [current, setCurrent] = useState<{ question: string; error: string | null } | null>(null);
  const request = useRef<AbortController | null>(null);
  const feed = useRef<HTMLDivElement>(null);
  const composer = useRef<HTMLFormElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const feedShown = useRef(false);

  const isPending = current !== null && current.error === null;
  const trimmedDraft = draft.trim();
  // The API counts Unicode code points, not UTF-16 units.
  const draftLength = [...trimmedDraft].length;
  const isTooLong = draftLength > MAX_QUESTION_LENGTH;
  const canSend = draftLength > 0 && !isTooLong && !isPending;
  const nextId = (exchanges.at(-1)?.id ?? -1) + 1;
  // One list keeps the question element in place when its answer arrives, so it is announced once.
  const feedItems: { id: number; question: string; exchange?: AssistantExchange }[] = exchanges.map(
    (exchange) => ({ id: exchange.id, question: exchange.question, exchange }),
  );
  if (transientAnswer) {
    feedItems.push({ id: transientAnswer.id, question: transientAnswer.question, exchange: transientAnswer });
  }
  if (current) feedItems.push({ id: nextId, question: current.question });

  useEffect(() => () => request.current?.abort(), []);

  useEffect(() => {
    if (restore !== 'checking') return;
    const controller = new AbortController();
    const generation = assistantHistoryGeneration();
    const stored = loadAssistantHistory(owner);
    void currentHistory(companyId, stored, controller.signal).then((history) => {
      if (controller.signal.aborted) return;
      if (generation === assistantHistoryGeneration()) {
        if (history !== stored) saveAssistantHistory(owner, history);
        setExchanges(history);
      }
      setRestore('ready');
    }).catch(() => {
      if (!controller.signal.aborted) setRestore('failed');
    });
    return () => controller.abort();
  }, [companyId, owner, restore]);

  useEffect(() => {
    const latest = feed.current?.lastElementChild;
    if (feed.current && latest instanceof HTMLElement) {
      // Only new messages scroll smoothly. index.css turns this off for prefers-reduced-motion.
      feed.current.style.scrollBehavior = feedShown.current ? 'smooth' : 'auto';
      feed.current.scrollTop = latest.offsetTop - 16;
    }
    feedShown.current = true;
  }, [exchanges, transientAnswer, current]);

  // useMutation is not used here: its cache would keep the dialog after the page is closed.
  const ask = async (question: string) => {
    if (request.current) return;
    const controller = new AbortController();
    const generation = assistantHistoryGeneration();
    request.current = controller;
    setTransientAnswer(null);
    setCurrent({ question, error: null });
    field.current?.focus();
    try {
      const history = await currentHistory(companyId, exchanges, controller.signal);
      if (controller.signal.aborted) return;
      if (generation !== assistantHistoryGeneration()) {
        setCurrent(null);
        setExchanges([]);
        return;
      }
      if (history !== exchanges) {
        setExchanges(history);
        saveAssistantHistory(owner, history);
      }
      const { answer, chats, degraded, history_truncated } = await queryAssistant(
        companyId,
        { question, history: toAssistantTurns(history) },
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setCurrent(null);
      // The session may have ended before this component is unmounted.
      if (generation !== assistantHistoryGeneration()) return;
      const exchange = { id: nextId, question, answer, chats, degraded, history_truncated };
      const next = limitExchanges([...history, exchange]);
      setExchanges(next);
      if (next.length) saveAssistantHistory(owner, next);
      else {
        clearAssistantHistory();
        setTransientAnswer(exchange);
      }
    } catch (error) {
      if (controller.signal.aborted) return;
      setCurrent({ question, error: assistantErrorText(error) });
    } finally {
      if (request.current === controller) request.current = null;
    }
    // Do not take the focus away if the user has moved it to another control while waiting.
    const focused = document.activeElement;
    if (!focused || focused === document.body || composer.current?.contains(focused)) field.current?.focus();
  };

  const cancelRequest = () => {
    request.current?.abort();
    request.current = null;
    setCurrent(null);
    field.current?.focus();
  };

  const stop = () => {
    if (current && !trimmedDraft) setDraft(current.question);
    cancelRequest();
  };

  const clear = () => {
    cancelRequest();
    clearAssistantHistory();
    setTransientAnswer(null);
    setExchanges([]);
  };

  const sendDraft = () => {
    if (!canSend) return;
    setDraft('');
    void ask(trimmedDraft);
  };

  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.key !== 'Enter' || event.shiftKey) return;
    // Safari reports the Enter that confirms an IME composition only through keyCode 229.
    if (event.nativeEvent.isComposing || event.keyCode === 229) return;
    event.preventDefault();
    sendDraft();
  };

  if (restore === 'checking') return <LoadingState label="Проверяем доступ к истории диалога…" />;
  if (restore === 'failed') {
    return (
      <div className="space-y-3 p-4">
        <ErrorState
          title="Не удалось проверить доступ к истории диалога"
          description="Повторите проверку или очистите диалог, чтобы начать новый."
          onRetry={() => setRestore('checking')}
        />
        <Button variant="ghost" onClick={() => { clear(); setRestore('ready'); }}>Очистить диалог</Button>
      </div>
    );
  }

  return (
    <section className="flex h-full min-h-0 flex-col" aria-label="Диалог с AI-помощником">
      {transientAnswer && <p role="status" className="p-4 text-sm text-amber-800">
        Достигнут лимит чатов. История очищена. Ответ виден до следующего вопроса или ухода со страницы.
      </p>}
      <div
        ref={feed}
        role="log"
        aria-live="polite"
        aria-label="Сообщения"
        tabIndex={0}
        className="relative min-h-0 flex-1 space-y-6 overflow-y-auto px-4 py-4 outline-offset-[-2px] sm:px-6"
      >
        {feedItems.map((item) => <FeedItem key={item.id} question={item.question} exchange={item.exchange} />)}
        {feedItems.length === 0 && (
          <EmptyState
            icon={MessageCircleQuestionMark}
            title="Спросите о переписках"
            description="Например: «Покажи диалоги за последний месяц, где обсуждали скидку». Помощник ищет только в доступных вам чатах."
            className="h-full"
          />
        )}
      </div>
      <form
        ref={composer}
        className="shrink-0 border-t border-stone-200 bg-white px-4 py-3 sm:px-6"
        onSubmit={(event) => {
          event.preventDefault();
          sendDraft();
        }}
      >
        <div className="mx-auto max-w-3xl space-y-2">
          {isPending && <LoadingState label="Помощник ищет ответ…" className="justify-start p-0" />}
          {current?.error && (
            <ErrorState title="Ответ не получен" description={current.error} onRetry={() => void ask(current.question)} />
          )}
          <label htmlFor="assistant-question" className="block text-xs font-medium text-stone-700">Вопрос помощнику</label>
          <Textarea
            id="assistant-question"
            ref={field}
            rows={2}
            className="max-h-40 min-h-16 resize-none"
            placeholder="Какие чаты нужно найти?"
            value={draft}
            onChange={(event) => setDraft(event.target.value)}
            onKeyDown={onKeyDown}
            aria-invalid={isTooLong}
            aria-describedby="assistant-question-length"
          />
          <div className="flex flex-wrap items-center gap-2">
            <p
              id="assistant-question-length"
              className={cn('mr-auto text-xs tabular-nums', isTooLong ? 'text-red-700' : 'text-stone-500')}
            >
              {isTooLong && 'Вопрос слишком длинный: '}{draftLength} из {MAX_QUESTION_LENGTH}
            </p>
            {feedItems.length > 0 && (
              <Button variant="ghost" size="sm" onClick={clear}>
                <Eraser className="size-4" aria-hidden="true" /> Очистить диалог
              </Button>
            )}
            {isPending ? (
              <Button key="stop" variant="secondary" size="sm" onClick={stop}>
                <Square className="size-4" aria-hidden="true" /> Остановить
              </Button>
            ) : (
              <Button key="send" type="submit" size="sm" disabled={!canSend}>
                <Send className="size-4" aria-hidden="true" /> Отправить
              </Button>
            )}
          </div>
        </div>
      </form>
    </section>
  );
}

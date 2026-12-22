import type { input, output } from 'zod';
import type { Assert, Equal } from './assertions';
import type { CreateUserInput, LookupInput, Overrides, Palette, RouterInputs, RouterOutputs, Shelf, Team, Wire } from './trpc';
import { CreateUserInputSchema as standard, LookupInputSchema, OverridesSchema, PaletteSchema, ShelfSchema, TeamSchema, WireSchema } from './schemas';
import {
  CreateUserInputSchema as mini,
  LookupInputSchema as LookupInputMini,
  OverridesSchema as OverridesMini,
  PaletteSchema as PaletteMini,
  ShelfSchema as ShelfMini,
  TeamSchema as TeamMini,
  WireSchema as WireMini,
} from './schemas-mini';
import { goWire } from './wire';

type ExpectedInput = {
  name: string;
  email: string;
  nickname?: string;
  labels: string[];
  internalId?: string;
  audit?: { author: string };
};

// zod_omit keeps the field in the schema with its TypeScript type and no
// runtime check, so parsed values stay assignable to the procedure input.
type DomainContract = Assert<Equal<CreateUserInput, ExpectedInput>>;
type RouterContract = Assert<Equal<RouterInputs['user']['create'], ExpectedInput>>;
type StandardInput = Assert<Equal<input<typeof standard>, ExpectedInput>>;
type StandardOutput = Assert<Equal<output<typeof standard>, ExpectedInput>>;
type MiniInput = Assert<Equal<input<typeof mini>, ExpectedInput>>;
type MiniOutput = Assert<Equal<output<typeof mini>, ExpectedInput>>;

const minimal = { name: 'Alice', email: 'alice@example.com', labels: [] } satisfies input<typeof standard>;
const complete = { ...minimal, nickname: 'Al' } satisfies input<typeof mini>;
const omitted = { ...minimal, internalId: 'internal' } satisfies input<typeof standard>;
// @ts-expect-error email remains required in the schema
const missing = { name: 'Alice', labels: [] } satisfies input<typeof standard>;
// @ts-expect-error validate omitempty admits an empty list but keeps its key required, like the TypeScript type
const unlisted = { name: 'Alice', email: 'alice@example.com' } satisfies input<typeof mini>;
// @ts-expect-error optional strings do not become nullable
const nullable = { ...minimal, nickname: null } satisfies input<typeof mini>;
// @ts-expect-error omitted fields keep their TypeScript type
const mistyped = { ...minimal, internalId: 5 } satisfies input<typeof standard>;
// @ts-expect-error omitted named types keep their structure
const misshapen = { ...minimal, audit: { author: 5 } } satisfies input<typeof mini>;

const parsed = standard.parse(minimal);
const parsedMini = mini.parse(complete);
type ParsedName = Assert<Equal<typeof parsed.name, string>>;
type ParsedMiniLabels = Assert<Equal<typeof parsedMini.labels, string[]>>;
type ParsedInternal = Assert<Equal<typeof parsed.internalId, string | undefined>>;
const forwarded: CreateUserInput = standard.parse(omitted);
const forwardedAudit: CreateUserInput = mini.parse({ ...minimal, audit: { author: '' } });
void forwarded;
void forwardedAudit;

// A map keyed by a named string holds any key, so its values are never
// undefined, while the constants of a key type or a rule choosing the keys
// make the map sparse. All three recurse, which makes the schemas state their
// own types.
type TeamMembers = Assert<Equal<Team['members'], { [key: string]: Team | null }>>;
const leaf = { name: 'leaf', members: {}, shades: {}, roles: {} } satisfies input<typeof TeamSchema>;
const team = { name: 'root', members: { ada: leaf }, shades: { light: leaf }, roles: { lead: leaf } } satisfies input<typeof TeamMini>;
// @ts-expect-error a rule on the keys names every key the map may hold
const unknownRole = { ...leaf, roles: { owner: leaf } } satisfies input<typeof TeamSchema>;
const forwardedTeam: Team = TeamSchema.parse(team);
const forwardedTeamMini: Team = TeamMini.parse(team);
const member: Team | null = TeamSchema.parse(team).members['ada'];
const memberMini: Team | null = TeamMini.parse(team).members['ada'];
void forwardedTeam;
void forwardedTeamMini;
void member;
void memberMini;

// A tstype on a zod_omit field is the field's type in the schema as well,
// whatever TypeScript it is written in. A type the generated files declare
// keeps its structure.
type ExpectedOverrides = {
  tags?: string[];
  frozen?: readonly string[];
  at?: Date;
  callback?: { cb: () => void; name: string };
  reviewer?: { author: string } | null;
  note?: { author: string };
  lookup?: { a?: 'a'; b?: 'b' };
  signer?: { Audit(): { author: string }; sign<T>(by: T): T };
  chain?: ({ author: string } | null)[];
  kind: string;
  details: {
    when?: Date;
    notify?: (at: Date) => string[];
    readonly 'content-version': string;
    checked: 'a;b' | 'c:d';
  };
  modes: { mode: 'a' | 'b' }[];
  spans: { 'a|b': string }[];
};
type ExpectedOmitted = Pick<
  ExpectedOverrides,
  'tags' | 'frozen' | 'at' | 'callback' | 'reviewer' | 'note' | 'lookup' | 'signer' | 'chain'
>;
type OverridesContract = Assert<Equal<Overrides, ExpectedOverrides>>;
type OverridesRouter = Assert<Equal<RouterInputs['overrides']['save'], Overrides>>;
type Omitted<T> = Pick<T, keyof ExpectedOmitted & keyof T>;
type OmittedInput = Assert<Equal<Omitted<input<typeof OverridesSchema>>, ExpectedOmitted>>;
type OmittedOutput = Assert<Equal<Omitted<output<typeof OverridesSchema>>, ExpectedOmitted>>;
type OmittedMiniInput = Assert<Equal<Omitted<input<typeof OverridesMini>>, ExpectedOmitted>>;
type OmittedMiniOutput = Assert<Equal<Omitted<output<typeof OverridesMini>>, ExpectedOmitted>>;
type NestedWhen = Assert<Equal<output<typeof OverridesSchema>['details']['when'], Date | undefined>>;
type NestedNotify = Assert<Equal<output<typeof OverridesMini>['details']['notify'], ((at: Date) => string[]) | undefined>>;
type BasicInstance = Assert<Equal<output<typeof OverridesSchema>['kind'], string>>;
type ModesOutput = Assert<Equal<RouterOutputs['overrides']['modes'], ExpectedOverrides['modes']>>;
type SpansOutput = Assert<Equal<RouterOutputs['overrides']['spans'], ExpectedOverrides['spans']>>;
const overrides = {
  tags: ['a'],
  at: new Date(0),
  callback: { cb: () => {}, name: 'done' },
  reviewer: { author: 'Ada' },
  kind: 'note',
  details: { when: new Date(0), notify: () => [], 'content-version': '1', checked: 'a;b' },
  modes: [{ mode: 'a' }],
  spans: [{ 'a|b': 'x' }],
} satisfies input<typeof OverridesSchema>;
// @ts-expect-error an overridden field keeps its element type
const mistypedTags = { ...overrides, tags: [1] } satisfies input<typeof OverridesSchema>;
// @ts-expect-error a named type inside an override keeps its structure
const misshapenReviewer = { ...overrides, reviewer: { author: 5 } } satisfies input<typeof OverridesMini>;
// @ts-expect-error a function type survives with its other properties
const missingName = { ...overrides, callback: { cb: () => {} } } satisfies input<typeof OverridesSchema>;

// A generic alias is its right-hand side, so both spellings admit the null a
// fixed array's zero elements decode to.
type ExpectedPairs = { [key: string]: { values: { tags: string[] | null }[] } };
type LookupContract = Assert<Equal<LookupInput, { aliased: ExpectedPairs; direct: ExpectedPairs }>>;
// So does an anonymous struct a procedure returns, and one it takes keeps
// apart the instantiations TypeScript writes alike.
type WrappedContract = Assert<Equal<RouterOutputs['lookup']['wrapped'], { direct: ExpectedPairs }>>;
type MeasureContract = Assert<Equal<RouterInputs['lookup']['measure'], { narrow: { values: number[] }; wide: { values: number[] } }>>;
type LookupRouter = Assert<Equal<RouterInputs['lookup']['save'], LookupInput>>;
type LookupOutputs = Assert<Equal<RouterOutputs['lookup']['aliased'], RouterOutputs['lookup']['direct']>>;
type LookupOutput = Assert<Equal<RouterOutputs['lookup']['aliased'], ExpectedPairs>>;
const pairs = { first: { values: [{ tags: ['a'] }] } };
const forwardedLookup: LookupInput = LookupInputSchema.parse({ aliased: pairs, direct: pairs });
const forwardedLookupMini: LookupInput = LookupInputMini.parse({ aliased: pairs, direct: pairs });
void forwardedLookup;
void forwardedLookupMini;

// The fixed arrays of aliases parse to what the procedure takes.
const shelf = {
  labels: ['a'],
  discount: [null],
  rows: [{ tags: ['a'] }],
  frames: [{ items: [{ tags: ['a'] }] }],
  row: { tags: [] },
};
const forwardedShelf: Shelf = ShelfSchema.parse(shelf);
const forwardedShelfMini: Shelf = ShelfMini.parse(shelf);
void forwardedShelf;
void forwardedShelfMini;

// The schema of a generic instance parses what Go sends to the type the
// procedure takes, in both styles.
const forwardedWire: Wire = WireSchema.parse(goWire);
const forwardedWireMini: Wire = WireMini.parse(goWire);
type WireParsed = Assert<Equal<output<typeof WireSchema>, Wire>>;
type WireParsedMini = Assert<Equal<output<typeof WireMini>, Wire>>;
void forwardedWire;
void forwardedWireMini;

// A named scalar with constants keeps them in a field the schema omits.
type PaletteParsed = Assert<Equal<output<typeof PaletteSchema>, Palette>>;
type PaletteParsedMini = Assert<Equal<output<typeof PaletteMini>, Palette>>;

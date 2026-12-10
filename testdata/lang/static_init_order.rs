// A static may read statics declared after it (rustc evaluates them at
// compile time): directly, through a const, and nested behind references.
struct Node {
    name: &'static str,
    next: Option<&'static Node>,
}

static HEAD: Node = Node { name: "head", next: Some(&MID) };
static MID: Node = Node { name: "mid", next: Some(&TAIL) };
static TAIL: Node = Node { name: "tail", next: None };

static TOTAL: &[u32] = &[FIRST, SECOND_PLUS];
const SECOND_PLUS: u32 = SECOND + 1;
static FIRST: u32 = 10;
static SECOND: u32 = 20;

static WORDS: Wrap = Wrap(&[LATE, "x"]);
struct Wrap(&'static [&'static str]);
static LATE: &str = "late";

fn main() {
    let mut n = Some(&HEAD);
    while let Some(x) = n {
        print!("{} ", x.name);
        n = x.next;
    }
    println!();
    println!("{:?} {:?}", TOTAL, WORDS.0);
}

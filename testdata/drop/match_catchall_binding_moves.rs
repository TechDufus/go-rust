// A by-value catch-all binding `kind => v.push(Hir { kind, .. })` moves the
// matched local: it is not dropped again at scope end (regex-syntax Hir::concat,
// whose iterative Drop would empty the moved capture).
use std::mem;

#[derive(Clone, Debug)]
struct Hir {
    kind: HirKind,
    props: Box<u32>,
}

#[derive(Clone, Debug)]
enum HirKind {
    Empty,
    Literal(Box<[u8]>),
    Capture(Capture),
    Concat(Vec<Hir>),
    Alternation(Vec<Hir>),
}

#[derive(Clone, Debug)]
struct Capture {
    index: u32,
    sub: Box<Hir>,
}

impl HirKind {
    fn subs(&self) -> &[Hir] {
        match *self {
            HirKind::Empty | HirKind::Literal(_) => &[],
            HirKind::Capture(Capture { ref sub, .. }) => core::slice::from_ref(sub),
            HirKind::Concat(ref subs) => subs,
            HirKind::Alternation(ref subs) => subs,
        }
    }
}

impl Hir {
    fn kind(&self) -> &HirKind {
        &self.kind
    }
    fn empty() -> Hir {
        Hir { kind: HirKind::Empty, props: Box::new(0) }
    }
    fn lit(s: &str) -> Hir {
        Hir { kind: HirKind::Literal(s.as_bytes().into()), props: Box::new(1) }
    }
    fn into_parts(mut self) -> (HirKind, Box<u32>) {
        (mem::replace(&mut self.kind, HirKind::Empty), mem::replace(&mut self.props, Box::new(9)))
    }
    fn concat(subs: Vec<Hir>) -> Hir {
        let mut new = vec![];
        for sub in subs {
            let (kind, props) = sub.into_parts();
            match kind {
                HirKind::Empty => {}
                kind => new.push(Hir { kind, props }),
            }
        }
        Hir { kind: HirKind::Concat(new), props: Box::new(2) }
    }
}

impl Drop for Hir {
    fn drop(&mut self) {
        match *self.kind() {
            HirKind::Empty | HirKind::Literal(_) => return,
            HirKind::Capture(ref x) if x.sub.kind.subs().is_empty() => return,
            HirKind::Concat(ref x) if x.is_empty() => return,
            HirKind::Alternation(ref x) if x.is_empty() => return,
            _ => {}
        }
        let mut stack = vec![mem::replace(self, Hir::empty())];
        while let Some(mut expr) = stack.pop() {
            match expr.kind {
                HirKind::Empty | HirKind::Literal(_) => {}
                HirKind::Capture(ref mut x) => {
                    stack.push(mem::replace(&mut x.sub, Hir::empty()));
                }
                HirKind::Concat(ref mut x) => {
                    stack.extend(x.drain(..));
                }
                HirKind::Alternation(ref mut x) => {
                    stack.extend(x.drain(..));
                }
            }
        }
    }
}

fn main() {
    let alt = Hir { kind: HirKind::Alternation(vec![Hir::lit("ab"), Hir::lit("cd")]), props: Box::new(3) };
    let cap = Hir { kind: HirKind::Capture(Capture { index: 1, sub: Box::new(alt) }), props: Box::new(4) };
    let cat = Hir::concat(vec![cap, Hir::lit("e")]);
    println!("{:?}", cat.kind);
}

// `Cap { ref sub }` matched through a reference: the explicit `ref` binds the
// same &Box<Hir> as default binding would; assigning it to `hir: &Hir` and
// slice::from_ref(sub) wanted as &[Hir] deref-coerce the Box (regex-syntax).
#[derive(Debug, Clone)]
enum Kind {
    Lit(u8),
    Cap(Cap),
    Concat(Vec<Hir>),
}

#[derive(Debug, Clone)]
struct Cap {
    sub: Box<Hir>,
}

#[derive(Debug, Clone)]
struct Hir {
    kind: Kind,
}

impl Hir {
    fn kind(&self) -> &Kind {
        &self.kind
    }
}

impl Kind {
    fn subs(&self) -> &[Hir] {
        use core::slice::from_ref;
        match *self {
            Kind::Lit(_) => &[],
            Kind::Cap(Cap { ref sub }) => from_ref(sub),
            Kind::Concat(ref subs) => subs,
        }
    }
}

fn top_concat(mut hir: &Hir) -> Option<Vec<Hir>> {
    loop {
        hir = match hir.kind() {
            Kind::Lit(_) => return None,
            Kind::Cap(Cap { ref sub }) => sub,
            Kind::Concat(ref subs) => return Some(subs.clone()),
        };
    }
}

fn main() {
    let inner = Hir { kind: Kind::Concat(vec![Hir { kind: Kind::Lit(1) }, Hir { kind: Kind::Lit(2) }]) };
    let h = Hir { kind: Kind::Cap(Cap { sub: Box::new(Hir { kind: Kind::Cap(Cap { sub: Box::new(inner) }) }) }) };
    println!("{:?}", top_concat(&h).map(|v| v.len()));
    println!("{:?}", top_concat(&Hir { kind: Kind::Lit(3) }));
    println!("{} {} {}", h.kind().subs().len(), Kind::Lit(0).subs().len(), h.kind().subs()[0].kind().subs().len());
}

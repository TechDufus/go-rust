// `self.kind.fmt(f)` inside a Debug impl formats a derived-Debug enum whose
// field type has a manual Debug impl (regex-syntax Hir -> HirKind ->
// hir::Literal): the nested impl is used, also under {:#?}.
mod ast {
    #[derive(Clone, Debug)]
    pub struct Literal {
        pub c: char,
    }
}

mod debug {
    pub(crate) struct Bytes<'a>(pub(crate) &'a [u8]);
    impl<'a> core::fmt::Debug for Bytes<'a> {
        fn fmt(&self, f: &mut core::fmt::Formatter) -> core::fmt::Result {
            write!(f, "\"")?;
            for &b in self.0 {
                write!(f, "{}", b as char)?;
            }
            write!(f, "\"")
        }
    }
}

mod hir {
    #[derive(Clone, Eq, PartialEq)]
    pub struct Literal(pub Box<[u8]>);

    impl core::fmt::Debug for Literal {
        fn fmt(&self, f: &mut core::fmt::Formatter) -> core::fmt::Result {
            crate::debug::Bytes(&self.0).fmt(f)
        }
    }

    #[derive(Clone, Debug)]
    pub enum HirKind {
        Literal(Literal),
        Concat(Vec<HirKind>),
    }

    pub struct Hir {
        pub kind: HirKind,
    }

    impl core::fmt::Debug for Hir {
        fn fmt(&self, f: &mut core::fmt::Formatter) -> core::fmt::Result {
            self.kind.fmt(f)
        }
    }
}

fn main() {
    let a = ast::Literal { c: 'x' };
    println!("{:?}", a);
    let l = hir::Literal(Box::from(&b"ab"[..]));
    let k = hir::HirKind::Concat(vec![hir::HirKind::Literal(l.clone())]);
    let h = hir::Hir { kind: k.clone() };
    println!("{:?}", h);
    println!("{:#?}", h);
}

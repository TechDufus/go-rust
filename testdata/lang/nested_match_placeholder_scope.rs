// A match arm yielding `(.., None)` merged with a nested match yielding
// `(.., Some(alt))` types the tuple from the later arm (regex pop_group), and
// fn-local `use self::E::*` variants win over a same-named struct imported in an
// outer module (resolution is per scope, not per path node).
use std::cell::RefCell;

mod ast {
    #[derive(Debug)]
    pub struct Span {
        pub end: usize,
    }
    #[derive(Debug)]
    pub struct Alternation {
        pub span: Span,
        pub asts: Vec<Ast>,
    }
    #[derive(Debug)]
    pub struct Concat {
        pub span: Span,
        pub asts: Vec<Ast>,
    }
    #[derive(Debug)]
    pub struct Group {
        pub span: Span,
        pub ast: Box<Ast>,
    }
    #[derive(Debug)]
    pub enum Ast {
        Empty,
        Alternation(Box<Alternation>),
        Concat(Box<Concat>),
        Group(Box<Group>),
    }
    impl Concat {
        pub fn into_ast(self) -> Ast {
            Ast::Concat(Box::new(self))
        }
    }
    impl Alternation {
        pub fn into_ast(self) -> Ast {
            Ast::Alternation(Box::new(self))
        }
    }
}

mod parse {
    use super::ast::{self, Ast};
    use std::cell::RefCell;

    pub enum GroupState {
        Group { concat: ast::Concat, group: ast::Group, ignore_whitespace: bool },
        Alternation(ast::Alternation),
    }

    pub struct Parser {
        pub stack_group: RefCell<Vec<GroupState>>,
    }

    impl Parser {
        pub fn pop_group(&self, mut group_concat: ast::Concat) -> Result<ast::Concat, String> {
            use self::GroupState::*;
            let mut stack = self.stack_group.borrow_mut();
            let (mut prior_concat, mut group, ignore_whitespace, alt) = match stack.pop() {
                Some(Group { concat, group, ignore_whitespace }) => (concat, group, ignore_whitespace, None),
                Some(Alternation(alt)) => match stack.pop() {
                    Some(Group { concat, group, ignore_whitespace }) => (concat, group, ignore_whitespace, Some(alt)),
                    None | Some(Alternation(_)) => {
                        return Err("unopened".to_string());
                    }
                },
                None => return Err("empty".into()),
            };
            group_concat.span.end = 5;
            group.span.end = 6;
            match alt {
                Some(mut alt) => {
                    alt.span.end = group_concat.span.end;
                    alt.asts.push(group_concat.into_ast());
                    group.ast = Box::new(alt.into_ast());
                }
                None => {
                    group.ast = Box::new(group_concat.into_ast());
                }
            }
            prior_concat.asts.push(Ast::Group(Box::new(group)));
            println!("ws {}", ignore_whitespace);
            Ok(prior_concat)
        }
    }
}

use parse::{GroupState, Parser};
use ast::{Alternation, Ast, Concat, Group, Span};
fn concat(e: usize) -> Concat {
    Concat { span: Span { end: e }, asts: vec![] }
}

fn group() -> Group {
    Group { span: Span { end: 0 }, ast: Box::new(Ast::Empty) }
}

fn main() {
    let p = Parser {
        stack_group: RefCell::new(vec![
            GroupState::Group { concat: concat(1), group: group(), ignore_whitespace: true },
            GroupState::Alternation(Alternation { span: Span { end: 2 }, asts: vec![] }),
        ]),
    };
    println!("{:?}", p.pop_group(concat(3)));
    let q = Parser { stack_group: RefCell::new(vec![GroupState::Group { concat: concat(1), group: group(), ignore_whitespace: false }]) };
    println!("{:?}", q.pop_group(concat(4)));
    println!("{:?}", q.pop_group(concat(4)));
}

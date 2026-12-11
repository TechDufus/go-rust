use regex_syntax::hir::{Hir, HirKind, Look};
use regex_syntax::{ast, escape, is_meta_character, Parser, ParserBuilder};

fn main() {
    let hir = Parser::new().parse(r"a+b|[0-9]{2,3}").unwrap();
    println!("{}", hir);
    println!("{:?}", hir.kind().clone() == HirKind::Alternation(vec![]));
    if let HirKind::Alternation(alts) = hir.kind() {
        println!("{}", alts.len());
        for a in alts {
            println!("{:?}", a);
        }
    }
    let p = hir.properties();
    println!("{:?} {:?} {}", p.minimum_len(), p.maximum_len(), p.is_utf8());
    println!("{} {}", p.is_alternation_literal(), p.look_set().contains(Look::Start));

    let anchored = Parser::new().parse(r"^(?i)foo.*bar$").unwrap();
    let ap = anchored.properties();
    println!("{} {} {:?}", ap.look_set_prefix().contains(Look::Start), ap.look_set_suffix().contains(Look::End), ap.static_explicit_captures_len());

    let ast_node = ast::parse::Parser::new().parse(r"(?P<n>x)y*[a-c]").unwrap();
    println!("{:?}", std::mem::discriminant(&ast_node) == std::mem::discriminant(&ast_node));
    println!("{}", ast_node);

    println!("{}", escape("a.b*c(d)[e]"));
    println!("{} {}", is_meta_character('*'), is_meta_character('a'));
    println!("{} {}", regex_syntax::is_word_character('é'), regex_syntax::is_word_byte(b'-'));
    println!("{:?}", regex_syntax::try_is_word_character('_'));

    let err = Parser::new().parse(r"a(b").unwrap_err();
    println!("{}", err);
    let err = Parser::new().parse(r"[z-a]").unwrap_err();
    println!("{}", err);

    let ci = ParserBuilder::new().case_insensitive(true).unicode(false).build().parse("k").unwrap();
    println!("{:?}", ci);
    let lit = Hir::literal("abc".as_bytes());
    let cat = Hir::concat(vec![lit.clone(), Hir::class(regex_syntax::hir::Class::Bytes(regex_syntax::hir::ClassBytes::new([regex_syntax::hir::ClassBytesRange::new(b'0', b'9')])))]);
    println!("{} {}", cat, lit);
    let rep = Parser::new().parse(r"(?:ab){2,5}?").unwrap();
    println!("{} {:?}", rep, rep.properties().minimum_len());
    let mut ex = regex_syntax::hir::literal::Extractor::new();
    ex.kind(regex_syntax::hir::literal::ExtractKind::Prefix);
    let seq = ex.extract(&Parser::new().parse("(foo|foobar)baz").unwrap());
    println!("{:?} {:?}", seq.is_finite(), seq.literals().map(|l| l.iter().map(|x| String::from_utf8_lossy(x.as_bytes()).into_owned()).collect::<Vec<_>>()));
}

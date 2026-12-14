// `impl Default for &'_ Styles { fn default() -> Self { const STYLES: Styles
// = Styles::styled(); &STYLES } }` reached through `opt.unwrap_or_default()`
// (clap's Command::get_styles): the const is promoted to a static (its type
// holds Option<Color> fields), and the user impl answers `<&Styles>::default`.
#[derive(Debug, Clone, Copy)]
enum Color {
    Ansi(u8),
    Rgb(u8, u8, u8),
}

#[derive(Debug, Clone, Copy)]
struct Style(Option<Color>, bool);

#[derive(Debug, Clone)]
struct Styles {
    header: Style,
    literal: Style,
}

impl Styles {
    const fn plain() -> Self {
        Styles { header: Style(None, false), literal: Style(None, false) }
    }
    const fn styled() -> Self {
        Self::plain().header(Style(Some(Color::Ansi(1)), true)).literal(Style(Some(Color::Rgb(1, 2, 3)), false))
    }
    const fn header(mut self, s: Style) -> Self {
        self.header = s;
        self
    }
    const fn literal(mut self, s: Style) -> Self {
        self.literal = s;
        self
    }
    fn get_literal(&self) -> &Style {
        &self.literal
    }
}

impl Default for &'_ Styles {
    fn default() -> Self {
        const STYLES: Styles = Styles::styled();
        &STYLES
    }
}

struct Ext {
    styles: Option<Styles>,
}

impl Ext {
    fn get(&self) -> Option<&Styles> {
        self.styles.as_ref()
    }
}

fn styles_of(e: &Ext) -> &Styles {
    e.get().unwrap_or_default()
}

fn noise(n: u64) -> u64 {
    let a = [n; 64];
    a.iter().sum()
}

fn main() {
    let e = Ext { styles: None };
    let s = styles_of(&e);
    println!("{}", noise(3));
    let lit = &s.get_literal();
    println!("{:?} {:?}", s.header, lit);
    let e2 = Ext { styles: Some(Styles::plain()) };
    println!("{:?}", styles_of(&e2).literal);
}

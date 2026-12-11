use anstyle::{AnsiColor, Ansi256Color, Color, Effects, RgbColor, Style};

fn main() {
    let warn = Style::new().bold().fg_color(Some(AnsiColor::Yellow.into()));
    println!("{:?}", format!("{}warn{}", warn.render(), warn.render_reset()));
    let fancy = Style::new()
        .fg_color(Some(Color::Rgb(RgbColor(255, 128, 0))))
        .bg_color(Some(Ansi256Color(17).into()))
        .effects(Effects::UNDERLINE | Effects::ITALIC);
    println!("{:?}", fancy.render().to_string());
    println!("{:?}", fancy.get_effects());
    println!("{}", fancy.get_effects().contains(Effects::ITALIC));
    println!("{}", Style::new().is_plain());
    println!("{:?}", Style::new().render().to_string());
    println!("{:?}", AnsiColor::BrightBlue.render_fg().to_string());
    println!("{:?}", AnsiColor::Green.render_bg().to_string());
    println!("{:?}", Color::Ansi256(Ansi256Color(200)).render_fg().to_string());
    println!("{:?}", RgbColor(1, 2, 3).render_fg().to_string());
    println!("{:?}", Ansi256Color(9).into_ansi());
    println!("{:?}", Ansi256Color(100).into_ansi());
    println!("{:?}", AnsiColor::Red.bright(true));
    println!("{:?}", RgbColor(10, 20, 30).r());
    println!("{:?}", warn.underline_color(Some(AnsiColor::Red.into())).get_underline_color());
    println!("{}", Effects::BOLD.insert(Effects::DIMMED).iter().count());
    println!("{:?}", (Effects::BOLD | Effects::STRIKETHROUGH).render().to_string());
    println!("{}", warn == Style::new().bold().fg_color(Some(AnsiColor::Yellow.into())));
}

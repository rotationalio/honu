# HonuDB Website Design

This file records the brand colors of the HonuDB website at [honudb.dev](https://honudb.dev/) and how the site uses them. Read it before changing the site's styles or adding a page that needs color.

The site is built with Hugo and the [Hextra](https://imfing.github.io/hextra/) theme. All color customization lives in [`assets/css/custom.css`](assets/css/custom.css); the rest of the styling is Hextra's.

## Brand colors

The colors come from the logo, [`static/logo.png`](static/logo.png), which shades from green at the top to blue and navy at the bottom:

| Color | Hex       | HSL            | Role                                          |
| ----- | --------- | -------------- | --------------------------------------------- |
| Blue  | `#2771a4` | 204°, 62%, 40% | Primary: links, buttons, the active menu item |
| Green | `#1c8e72` | 165°, 67%, 33% | Accent: the hero, highlights, decoration      |
| Navy  | `#1a3e6e` | 214°, 62%, 27% | The end of the hero headline gradient         |

These values were sampled from the logo image, not taken from a brand guide, and the HSL values are rounded. If an official palette exists, it takes precedence.

## Colors in light and dark mode

Each color has a shade for light mode and a lighter shade for dark mode, so that it stays readable on the dark background (`#111`):

| Use                     | Light mode | Dark mode |
| ----------------------- | ---------- | --------- |
| Links and active menu   | `#236795`  | `#3b94cf` |
| Hero button background  | `#236795`  | `#256a98` |
| Accent green            | `#1c8e72`  | `#26c099` |
| Headline gradient       | green → blue → navy | green → blue (`#26c099` → `#53a1d5`) |

Text must meet WCAG AA contrast: 4.5:1 for body text and 3:1 for large text (24px, or 19px bold). The current colors measure:

| Pair                              | Light mode | Dark mode |
| --------------------------------- | ---------- | --------- |
| Links on the page background      | 6.1:1      | 5.7:1     |
| White text on the hero button     | 6.1:1      | 5.8:1     |
| Accent green on the background    | 4.1:1      | 8.1:1     |

Because the accent green is below 4.5:1 on white, use it only for large text, such as the hero headline, and for decoration such as dots, glows, and highlight backgrounds. Do not use it for body text or links.

## How the colors are set

**Primary color.** Hextra builds its whole primary palette, from `primary-50` to `primary-900`, out of three CSS variables: `--primary-hue`, `--primary-saturation`, and `--primary-lightness`. `custom.css` sets them in `:root` for light mode and in `.dark` for dark mode. Links and buttons use `primary-600`, which is 90% of `--primary-lightness`, so change the lightness with link contrast in mind and measure it again afterwards.

**Brand variables.** `custom.css` also defines `--honu-green`, `--honu-blue`, `--honu-navy`, and translucent tints of the green and blue (`--honu-green-tint`, `--honu-blue-tint`), again with separate values for dark mode. Use these variables rather than hex values in new styles, so that dark mode keeps working.

**Hero button in dark mode.** At the dark-mode lightness, Hextra's button blue is too light behind white text (3.3:1). `custom.css` overrides the two classes Hextra uses for the hero button background in dark mode with darker shades of the same blue.

**Utility classes.** Hextra ships a precompiled stylesheet with only the Tailwind classes its own templates use, all prefixed with `hx:`. A class that Hextra does not use, such as `hx:my-3`, has no effect in a page. Check that a class exists in the compiled CSS before using it, or add a class to `custom.css`.

## Components

These classes in `custom.css` apply the brand colors on the home page:

| Class                 | What it does                                                   |
| --------------------- | -------------------------------------------------------------- |
| `honu-hero-headline`  | Wraps the hero headline and gives it the green to blue gradient |
| `honu-hero-dot`       | The green dot in the hero badge                                 |
| `honu-feature-green`, `honu-feature-blue` | Green or blue glow behind a feature card; alternate them |
| `honu-badges`         | Lays out the status badges in one row                          |

The user guide shows one more component, the language links under the title of each page (`honu-languages`, from [`layouts/_partials/custom/content-begin.html`](layouts/_partials/custom/content-begin.html)). Each link is a pill with a blue tint border. The current language, marked with `aria-current`, is also filled with the blue tint. The text keeps the color of the body text, so that it is readable in both modes.

`<mark>` and selected text use the green tint as their background.

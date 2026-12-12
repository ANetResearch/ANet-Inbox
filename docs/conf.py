# Sphinx configuration for the ANet Inbox documentation.

project = "ANet Inbox"
copyright = "2026, ANet Research"
author = "ANet Research"
release = "0.3"
version = "0.3"

extensions = [
    "sphinx.ext.autosectionlabel",
    "sphinx.ext.todo",
]
autosectionlabel_prefix_document = True

templates_path = ["_templates"]
exclude_patterns = ["_build"]

html_theme = "sphinx_rtd_theme"
html_static_path = ["_static"]
html_css_files = ["anet.css"]
html_title = "ANet Inbox 0.2"
html_theme_options = {
    "navigation_depth": 3,
    "collapse_navigation": False,
    "style_external_links": True,
}

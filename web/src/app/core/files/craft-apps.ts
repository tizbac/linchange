export type CraftApp =
  | 'wordcraft'
  | 'gridcraft'
  | 'cadcraft'
  | 'deckcraft'
  | 'pdfcraft'
  | 'photocraft'
  | 'vectorcraft'
  | 'filmcraft'
  | 'lightcraft'
  | 'effectcraft'
  | 'designcraft'
  | 'figcraft'
  | 'texturecraft'
  | 'materialcraft'
  | 'soundcraft'
  | 'craft-anything'
  | 'solidcraft'
  | 'scadcraft'
  | 'mathcraft'
  | 'electcraft'
  | 'latexcraft'
  | 'fieldcraft'
  | 'camcraft'
  | 'layoutcraft'
  | 'openpcb'
  | 'marktext'
  | 'blender';

export interface CraftDocumentSpec {
  /** Brand name shown on the Apps page (the label names the document type). */
  name: string;
  label: string;
  defaultName: string;
  mime: string;
  template?: string;
  icon: string;
}

export const CRAFT_DOCUMENTS: Record<CraftApp, CraftDocumentSpec> = {
  wordcraft: {
    name: 'WordCraft',
    label: 'WordCraft document', defaultName: 'Document.docx',
    mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    template: 'craft-templates/wordcraft.docx', icon: '📝',
  },
  gridcraft: {
    name: 'GridCraft',
    label: 'GridCraft spreadsheet', defaultName: 'Spreadsheet.xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    template: 'craft-templates/gridcraft.xlsx', icon: '📊',
  },
  cadcraft: {
    name: 'CADCraft',
    label: 'CADCraft drawing', defaultName: 'Drawing.dxf',
    mime: 'application/dxf', template: 'craft-templates/cadcraft.dxf', icon: '📐',
  },
  deckcraft: {
    name: 'DeckCraft',
    label: 'DeckCraft presentation', defaultName: 'Presentation.pptx',
    mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    template: 'craft-templates/deckcraft.pptx', icon: '📽️',
  },
  pdfcraft: {
    name: 'PdfCraft',
    label: 'PdfCraft document', defaultName: 'Document.pdf',
    mime: 'application/pdf', template: 'craft-templates/pdfcraft.pdf', icon: '📕',
  },
  photocraft: {
    name: 'PhotoCraft',
    label: 'PhotoCraft image', defaultName: 'Image.psd',
    mime: 'image/vnd.adobe.photoshop', icon: '🖼️',
  },
  vectorcraft: {
    name: 'VectorCraft',
    label: 'VectorCraft artwork', defaultName: 'Artwork.vectorcraft',
    mime: 'application/json', template: 'craft-templates/vectorcraft.vectorcraft', icon: '🎨',
  },
  filmcraft: {
    name: 'FilmCraft',
    label: 'FilmCraft project', defaultName: 'Project.fcproj',
    mime: 'application/json', template: 'craft-templates/filmcraft.fcproj', icon: '🎞️',
  },
  lightcraft: {
    name: 'LightCraft',
    label: 'LightCraft library', defaultName: 'Library.lightcraft',
    mime: 'application/json', icon: '📷',
  },
  effectcraft: {
    name: 'EffectCraft',
    label: 'EffectCraft composition', defaultName: 'Composition.ecproj',
    mime: 'application/json', template: 'craft-templates/effectcraft.ecproj', icon: '✨',
  },
  designcraft: {
    name: 'DesignCraft',
    label: 'DesignCraft document', defaultName: 'Document.designcraft',
    mime: 'application/json', icon: '📰',
  },
  figcraft: {
    name: 'FigCraft',
    label: 'FigCraft design', defaultName: 'Design.figcraft',
    mime: 'application/json', icon: '🧩',
  },
  texturecraft: {
    name: 'TextureCraft',
    label: 'TextureCraft texture', defaultName: 'Texture.texturecraft',
    mime: 'application/octet-stream', icon: '🖌️',
  },
  materialcraft: {
    name: 'MaterialCraft',
    label: 'MaterialCraft material', defaultName: 'Material.sbs',
    mime: 'application/json', icon: '🧱',
  },
  soundcraft: {
    name: 'SoundCraft',
    label: 'SoundCraft session', defaultName: 'Session.soundcraft',
    mime: 'application/octet-stream', template: 'craft-templates/soundcraft.soundcraft', icon: '🎵',
  },
  'craft-anything': {
    name: 'Craft Anything',
    label: 'Craft Anything project', defaultName: 'Project.craftanything',
    mime: 'application/json', icon: '🛠️',
  },
  solidcraft: {
    name: 'SolidCraft',
    label: 'SolidCraft model', defaultName: 'Model.sc',
    mime: 'application/octet-stream', icon: '🧊',
  },
  scadcraft: {
    name: 'SCADCraft',
    label: 'SCADCraft model', defaultName: 'Model.scad',
    mime: 'text/plain', template: 'craft-templates/scadcraft.scad', icon: '🧰',
  },
  mathcraft: {
    name: 'MathCraft',
    label: 'MathCraft notebook', defaultName: 'Notebook.mthc',
    mime: 'application/json', template: 'craft-templates/mathcraft.mthc', icon: '🧮',
  },
  electcraft: {
    name: 'ElectCraft',
    label: 'ElectCraft schematic', defaultName: 'Project.ecsch',
    mime: 'application/x-electcraft-ecsch+json', template: 'craft-templates/electcraft.ecsch', icon: '⚡',
  },
  latexcraft: {
    name: 'LaTeXCraft',
    label: 'LaTeXCraft document', defaultName: 'Document.lyx',
    mime: 'text/plain', template: 'craft-templates/latexcraft.lyx', icon: '📜',
  },
  fieldcraft: {
    name: 'FieldCraft',
    label: 'FieldCraft model', defaultName: 'Model.fc',
    mime: 'application/octet-stream', icon: '🧪',
  },
  camcraft: {
    name: 'CamCraft',
    label: 'CamCraft project', defaultName: 'Project.camproj',
    mime: 'application/json', icon: '🔧',
  },
  layoutcraft: {
    name: 'LayoutCraft',
    label: 'LayoutCraft drawing', defaultName: 'Drawing.vsdx',
    mime: 'application/vnd.ms-visio.drawing', icon: '🗂️',
  },
  openpcb: {
    name: 'OpenPCB',
    label: 'OpenPCB project', defaultName: 'Board.openpcb',
    mime: 'application/json', icon: '🔌',
  },
  marktext: {
    name: 'MarkText',
    label: 'MarkText document', defaultName: 'Document.md',
    mime: 'text/markdown', icon: '📄',
  },
  blender: {
    name: 'Blender',
    label: 'Blender scene', defaultName: 'Scene.blend',
    mime: 'application/x-blender', icon: '🟠',
  },
};

export const CRAFT_APPS = (Object.keys(CRAFT_DOCUMENTS) as CraftApp[]).map((app) => ({
  app,
  ...CRAFT_DOCUMENTS[app],
}));

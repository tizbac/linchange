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
  | 'camcraft';

export interface CraftDocumentSpec {
  label: string;
  defaultName: string;
  mime: string;
  template?: string;
  icon: string;
}

export const CRAFT_DOCUMENTS: Record<CraftApp, CraftDocumentSpec> = {
  wordcraft: {
    label: 'WordCraft document', defaultName: 'Document.docx',
    mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
    template: 'craft-templates/wordcraft.docx', icon: '📝',
  },
  gridcraft: {
    label: 'GridCraft spreadsheet', defaultName: 'Spreadsheet.xlsx',
    mime: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    template: 'craft-templates/gridcraft.xlsx', icon: '📊',
  },
  cadcraft: {
    label: 'CADCraft drawing', defaultName: 'Drawing.dxf',
    mime: 'application/dxf', template: 'craft-templates/cadcraft.dxf', icon: '📐',
  },
  deckcraft: {
    label: 'DeckCraft presentation', defaultName: 'Presentation.pptx',
    mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation',
    template: 'craft-templates/deckcraft.pptx', icon: '📽️',
  },
  pdfcraft: {
    label: 'PdfCraft document', defaultName: 'Document.pdf',
    mime: 'application/pdf', template: 'craft-templates/pdfcraft.pdf', icon: '📕',
  },
  photocraft: {
    label: 'PhotoCraft image', defaultName: 'Image.psd',
    mime: 'image/vnd.adobe.photoshop', icon: '🖼️',
  },
  vectorcraft: {
    label: 'VectorCraft artwork', defaultName: 'Artwork.vectorcraft',
    mime: 'application/json', template: 'craft-templates/vectorcraft.vectorcraft', icon: '🎨',
  },
  filmcraft: {
    label: 'FilmCraft project', defaultName: 'Project.fcproj',
    mime: 'application/json', template: 'craft-templates/filmcraft.fcproj', icon: '🎞️',
  },
  lightcraft: {
    label: 'LightCraft library', defaultName: 'Library.lightcraft',
    mime: 'application/json', icon: '📷',
  },
  effectcraft: {
    label: 'EffectCraft composition', defaultName: 'Composition.ecproj',
    mime: 'application/json', template: 'craft-templates/effectcraft.ecproj', icon: '✨',
  },
  designcraft: {
    label: 'DesignCraft document', defaultName: 'Document.designcraft',
    mime: 'application/json', icon: '📰',
  },
  figcraft: {
    label: 'FigCraft design', defaultName: 'Design.figcraft',
    mime: 'application/json', icon: '🧩',
  },
  texturecraft: {
    label: 'TextureCraft texture', defaultName: 'Texture.texturecraft',
    mime: 'application/octet-stream', icon: '🖌️',
  },
  materialcraft: {
    label: 'MaterialCraft material', defaultName: 'Material.sbs',
    mime: 'application/json', icon: '🧱',
  },
  soundcraft: {
    label: 'SoundCraft session', defaultName: 'Session.soundcraft',
    mime: 'application/octet-stream', template: 'craft-templates/soundcraft.soundcraft', icon: '🎵',
  },
  'craft-anything': {
    label: 'Craft Anything project', defaultName: 'Project.craftanything',
    mime: 'application/json', icon: '🛠️',
  },
  solidcraft: {
    label: 'SolidCraft model', defaultName: 'Model.sc',
    mime: 'application/octet-stream', icon: '🧊',
  },
  scadcraft: {
    label: 'SCADCraft model', defaultName: 'Model.scad',
    mime: 'text/plain', template: 'craft-templates/scadcraft.scad', icon: '🧰',
  },
  mathcraft: {
    label: 'MathCraft notebook', defaultName: 'Notebook.mthc',
    mime: 'application/json', template: 'craft-templates/mathcraft.mthc', icon: '🧮',
  },
  electcraft: {
    label: 'ElectCraft schematic', defaultName: 'Project.ecsch',
    mime: 'application/x-electcraft-ecsch+json', template: 'craft-templates/electcraft.ecsch', icon: '⚡',
  },
  latexcraft: {
    label: 'LaTeXCraft document', defaultName: 'Document.lyx',
    mime: 'text/plain', template: 'craft-templates/latexcraft.lyx', icon: '📜',
  },
  fieldcraft: {
    label: 'FieldCraft model', defaultName: 'Model.fc',
    mime: 'application/octet-stream', icon: '🧪',
  },
  camcraft: {
    label: 'CamCraft project', defaultName: 'Project.camproj',
    mime: 'application/json', icon: '🔧',
  },
};

export const CRAFT_APPS = (Object.keys(CRAFT_DOCUMENTS) as CraftApp[]).map((app) => ({
  app,
  ...CRAFT_DOCUMENTS[app],
}));

package normalize

const (
	skillMachineLearning = "machine learning"
	skillDeepLearning    = "deep learning"
)

type Terms struct {
	Value string   `json:"value"`
	Words []string `json:"words"`
}

type Skill struct {
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

type Language struct {
	Seniority      []Terms  `json:"seniority"`
	SeniorityRoles []string `json:"seniorityRoles"`
	Employment     []Terms  `json:"employment"`
	Relocation     []Terms  `json:"relocation"`
	Remote         []Terms  `json:"remote"`
	Experience     []string `json:"experience"`
	ExperienceMin  []string `json:"experienceMin"`
	Proficiency    []string `json:"proficiency"`
	Languages      []Terms  `json:"languages"`
	Skills         []Skill  `json:"skills"`
	Required       []string `json:"required"`
	Preferred      []string `json:"preferred"`
}

type Lexicon struct {
	Languages map[string]Language `json:"languages"`
	Regions   map[string][]string `json:"regions"`
}

func terms(value string, words ...string) Terms {
	return Terms{Value: value, Words: words}
}

func skill(name string, aliases ...string) Skill {
	return Skill{Name: name, Aliases: aliases}
}

func DefaultLexicon() Lexicon {
	spoken := []Terms{
		terms("en", "english", "anglais", "ingles"),
		terms("fr", "french", "francais", "frances"),
		terms("es", "spanish", "espagnol", "espanol"),
		terms("de", "german", "allemand", "aleman"),
		terms("it", "italian", "italien", "italiano"),
		terms("pt", "portuguese", "portugais", "portugués"),
		terms("nl", "dutch", "neerlandais", "holandes"),
		terms("pl", "polish", "polonais", "polaco"),
		terms("ro", "romanian", "roumain", "rumano"),
		terms("el", "greek", "grec", "griego"),
		terms("sv", "swedish", "suedois", "sueco"),
		terms("da", "danish", "danois", "danes"),
		terms("fi", "finnish", "finnois", "fines"),
		terms("nb", "norwegian", "norvegien", "noruego"),
		terms("cs", "czech", "tcheque", "checo"),
		terms("hu", "hungarian", "hongrois", "hungaro"),
		terms("bg", "bulgarian", "bulgare", "bulgaro"),
		terms("hr", "croatian", "croate", "croata"),
		terms("sk", "slovak", "slovaque", "eslovaco"),
		terms("sl", "slovenian", "slovene", "esloveno"),
		terms("et", "estonian", "estonien", "estonio"),
		terms("lv", "latvian", "letton", "leton"),
		terms("lt", "lithuanian", "lituanien", "lituano"),
		terms("mt", "maltese", "maltais", "maltes"),
		terms("ga", "irish", "irlandais", "irlandes"),
		terms("ca", "catalan"),
		terms("eu", "basque", "vasco"),
		terms("gl", "galician", "galicien", "gallego"),
		terms("uk", "ukrainian", "ukrainien", "ucraniano"),
		terms("ru", "russian", "russe", "ruso"),
		terms("tr", "turkish", "turc", "turco"),
		terms("ar", "arabic", "arabe"),
		terms("he", "hebrew", "hebreu", "hebreo"),
		terms("zh", "chinese", "chinois", "chino", "mandarin"),
		terms("ja", "japanese", "japonais", "japones"),
		terms("ko", "korean", "coreen", "coreano"),
		terms("hi", "hindi"),
	}
	base := []Skill{
		skill("go", "go", "golang"),
		skill("python", "python", "python3"),
		skill("java", "java"),
		skill("javascript", "javascript", "js", "ecmascript"),
		skill("typescript", "typescript", "ts"),
		skill("c", "c"),
		skill("c++", "c++", "cpp"),
		skill("c#", "c#", "csharp"),
		skill("rust", "rust"),
		skill("ruby", "ruby", "ruby on rails", "rails"),
		skill("php", "php"),
		skill("swift", "swift"),
		skill("kotlin", "kotlin"),
		skill("scala", "scala"),
		skill("sql", "sql"),
		skill("nosql", "nosql"),
		skill("bash", "bash", "shell", "shell scripting"),
		skill("linux", "linux", "gnu/linux"),
		skill("docker", "docker", "dockerfile", "containers", "containerization"),
		skill("kubernetes", "kubernetes", "k8s"),
		skill("terraform", "terraform"),
		skill("ansible", "ansible"),
		skill("aws", "aws", "amazon web services"),
		skill("azure", "azure", "microsoft azure"),
		skill("gcp", "gcp", "google cloud", "google cloud platform"),
		skill("ci/cd", "ci/cd", "cicd", "ci cd", "continuous integration", "continuous delivery", "continuous deployment"),
		skill("git", "git"),
		skill("github", "github"),
		skill("gitlab", "gitlab"),
		skill("jenkins", "jenkins"),
		skill("prometheus", "prometheus"),
		skill("grafana", "grafana"),
		skill("kafka", "kafka", "apache kafka"),
		skill("rabbitmq", "rabbitmq"),
		skill("redis", "redis"),
		skill("postgresql", "postgresql", "postgres"),
		skill("mysql", "mysql"),
		skill("mongodb", "mongodb", "mongo"),
		skill("elasticsearch", "elasticsearch", "elastic"),
		skill("nginx", "nginx"),
		skill("networking", "networking", "tcp/ip", "dns"),
		skill("security", "security", "cybersecurity", "cyber security"),
		skill("appsec", "appsec", "application security"),
		skill("penetration testing", "penetration testing", "pentesting", "pentest"),
		skill("siem", "siem"),
		skill("iam", "iam"),
		skill("cryptography", "cryptography"),
		skill(skillMachineLearning, skillMachineLearning, "ml"),
		skill(skillDeepLearning, skillDeepLearning),
		skill("ai", "ai", "artificial intelligence"),
		skill("nlp", "nlp", "natural language processing"),
		skill("llm", "llm", "llms", "large language models", "large language model"),
		skill("pytorch", "pytorch"),
		skill("tensorflow", "tensorflow"),
		skill("pandas", "pandas"),
		skill("numpy", "numpy"),
		skill("scikit-learn", "scikit-learn", "sklearn"),
		skill("spark", "spark", "apache spark"),
		skill("airflow", "airflow"),
		skill("dbt", "dbt"),
		skill("react", "react", "reactjs"),
		skill("node.js", "node.js", "nodejs", "node"),
		skill("django", "django"),
		skill("flask", "flask"),
		skill("spring", "spring", "spring boot"),
		skill("rest", "rest", "restful", "rest api", "rest apis"),
		skill("graphql", "graphql"),
		skill("microservices", "microservices", "micro services"),
		skill("devops", "devops", "dev ops"),
		skill("sre", "sre", "site reliability engineering"),
		skill("cloud", "cloud", "cloud computing"),
		skill("embedded", "embedded"),
		skill("iac", "iac", "infrastructure as code", "infra as code"),
		skill("observability", "observability"),
		skill("monitoring", "monitoring", "supervision"),
		skill("agile", "agile"),
		skill("scrum", "scrum"),
		skill("kanban", "kanban"),
		skill("testing", "unit testing", "test automation", "automated testing"),
	}
	localized := map[string]map[string][]string{
		"en": {},
		"fr": {
			"security":           {"securite"},
			"cryptography":       {"cryptographie"},
			skillMachineLearning: {"apprentissage automatique", "apprentissage statistique"},
			skillDeepLearning:    {"apprentissage profond"},
			"ai":                 {"intelligence artificielle", "ia"},
			"nlp":                {"traitement du langage naturel"},
			"llm":                {"grands modeles de langage"},
			"embedded":           {"systemes embarques", "embarque"},
			"observability":      {"observabilite"},
			"cloud":              {"nuage"},
			"agile":              {"methodes agiles"},
			"testing":            {"tests unitaires"},
		},
		"es": {
			"security":           {"seguridad"},
			"cryptography":       {"criptografia"},
			skillMachineLearning: {"aprendizaje automático"},
			skillDeepLearning:    {"aprendizaje profundo"},
			"ai":                 {"inteligencia artificial", "ia"},
			"nlp":                {"procesamiento del lenguaje natural"},
			"llm":                {"modelos de lenguaje"},
			"embedded":           {"sistemas embebidos"},
			"observability":      {"observabilidad"},
			"cloud":              {"nube"},
			"microservices":      {"microservicios"},
			"agile":              {"metodologias agiles", "agil"},
			"testing":            {"pruebas unitarias"},
		},
	}
	seniority := map[string][]Terms{
		"en": {
			terms("executive", "executive", "c-level", "chief"),
			terms("director", "director"),
			terms("manager", "manager", "engineering manager", "head of engineering", "head of"),
			terms("principal", "principal"),
			terms("staff", "staff"),
			terms("lead", "lead", "tech lead", "team lead"),
			terms("senior", "senior", "sr"),
			terms("mid", "mid", "mid-level", "intermediate"),
			terms("associate", "associate"),
			terms("junior", "junior", "jr"),
			terms("entry", "entry", "entry level", "entry-level", "graduate", "new grad", "new graduate"),
			terms("intern", "intern", "internship"),
		},
		"fr": {
			terms("executive", "cadre dirigeant", "dirigeant"),
			terms("director", "directeur", "directrice"),
			terms("manager", "manager", "encadrant", "chef de projet"),
			terms("principal", "principal"),
			terms("staff", "staff"),
			terms("lead", "lead", "lead technique", "tech lead"),
			terms("senior", "senior", "confirme", "experimente"),
			terms("mid", "mid", "intermediaire"),
			terms("associate", "associate"),
			terms("junior", "junior"),
			terms("entry", "debutant", "jeune diplome"),
			terms("intern", "stagiaire", "stage"),
		},
		"es": {
			terms("executive", "ejecutivo", "director general"),
			terms("director", "director", "directora"),
			terms("manager", "gerente", "encargado", "jefe"),
			terms("principal", "principal"),
			terms("staff", "staff"),
			terms("lead", "lider", "lead", "lider tecnico"),
			terms("senior", "senior", "experimentado"),
			terms("mid", "semi senior", "semisenior", "mid"),
			terms("associate", "asociado"),
			terms("junior", "junior"),
			terms("entry", "inicial", "recien graduado", "entry"),
			terms("intern", "practicas", "pasantia", "becario", "practicante"),
		},
	}
	seniorityRoles := map[string][]string{
		"en": {"account executive", "sales executive", "executive assistant", "executive recruiter", "executive search"},
		"es": {"ejecutivo de cuentas", "ejecutivo de ventas", "asistente ejecutivo", "reclutador ejecutivo"},
	}
	employment := map[string][]Terms{
		"en": {
			terms("full_time", "full time", "full-time", "fulltime", "permanent"),
			terms("part_time", "part time", "part-time", "parttime"),
			terms("contract", "contract", "contractor", "fixed term", "fixed-term", "freelance"),
			terms("temporary", "temporary", "temp"),
			terms("internship", "internship", "intern", "placement", "industrial placement"),
			terms("apprenticeship", "apprenticeship", "apprentice"),
		},
		"fr": {
			terms("full_time", "cdi", "temps plein", "temps complet", "permanent"),
			terms("part_time", "mi-temps"),
			terms("contract", "cdd", "freelance", "indépendant", "contrat a duree determinee"),
			terms("temporary", "interim", "temporaire"),
			terms("internship", "stage", "stagiaire"),
			terms("apprenticeship", "alternance", "apprentissage", "contrat d'apprentissage", "contrat de professionnalisation"),
		},
		"es": {
			terms("full_time", "jornada completa", "tiempo completo", "indefinido", "contrato indefinido", "permanente"),
			terms("part_time", "tiempo parcial", "jornada parcial", "media jornada"),
			terms("contract", "freelance", "autonomo", "contrato temporal", "por obra"),
			terms("temporary", "temporal", "interino", "eventual"),
			terms("internship", "practicas", "pasantia", "becario", "practicante"),
			terms("apprenticeship", "aprendizaje", "aprendiz"),
		},
	}
	remote := map[string][]Terms{
		"en": {
			terms("remote", "remote", "fully remote", "full remote", "remote first", "remote-first", "work from home", "wfh", "telecommute"),
			terms("hybrid", "hybrid", "hybrid remote"),
			terms("onsite", "onsite", "on-site", "on site", "in office", "in-office", "office based", "office-based"),
		},
		"fr": {
			terms("remote", "teletravail", "teletravail complet", "a distance", "full remote"),
			terms("hybrid", "hybride", "mixte"),
			terms("onsite", "sur site", "presentiel", "en presentiel", "au bureau"),
		},
		"es": {
			terms("remote", "remoto", "teletrabajo", "a distancia", "desde casa", "home office", "trabajo remoto"),
			terms("hybrid", "hibrido", "mixto", "modelo hibrido"),
			terms("onsite", "presencial", "en oficina", "trabajo presencial"),
		},
	}
	relocation := map[string][]Terms{
		"en": {
			terms("false", "no relocation", "no visa sponsorship", "relocation is not provided", "relocation not available", "visa sponsorship is not available", "visa sponsorship is not provided", "visa sponsorship is not offered",
				"relocation assistance is not available", "relocation assistance is not provided", "relocation support is not available", "relocation support is not provided", "relocation package is not offered", "cannot sponsor visas", "cannot provide visa sponsorship"),
			terms("true", "relocation support", "relocation assistance", "relocation package", "relocation provided", "relocation available", "relocation offered", "relocation is offered", "relocation is provided", "relocation benefits", "relocation supported", "relocation is available", "we offer relocation", "visa sponsorship", "visa-sponsorship", "sponsor visas"),
		},
		"fr": {
			terms("false", "sans relocation", "pas de relocation", "sans relocalisation", "pas de relocalisation", "aucune aide au déménagement", "aucune aide à la relocalisation", "aucun parrainage de visa", "pas d'aide au déménagement", "pas d'aide à la relocalisation"),
			terms("true", "aide au déménagement", "aide à la mobilité", "aide à la relocalisation", "aide à la relocation", "accompagnement à la relocalisation", "aide au visa", "prise en charge du déménagement", "relocalisation prise en charge", "parrainage de visa", "sponsoring de visa", "sponsorship de visa"),
		},
		"es": {
			terms("false", "sin reubicación", "sin traslado", "no se ofrece reubicación", "sin patrocinio de visa", "sin patrocinio de visado"),
			terms("true", "ayuda para la reubicación", "ayuda a la reubicación", "apoyo a la reubicación", "ayuda para reubicación", "asistencia de reubicación", "ayuda de traslado", "ayuda de reubicación", "apoyo para la reubicación", "paquete de reubicación", "reubicación disponible", "ayuda para el traslado", "ayuda con la mudanza", "patrocinio de visa", "patrocinio de visado"),
		},
	}
	experience := map[string][]string{
		"en": {
			"years of experience", "years experience", "years' experience", "yrs of experience",
			"years of professional experience", "years of relevant experience", "years of industry experience",
			"years of hands-on experience", "years of work experience", "years of software experience",
			"years of engineering experience", "years of development experience",
			"years of software engineering experience", "years of it experience", "years of programming experience",
		},
		"fr": {"ans d'experience"},
		"es": {"anos de experiencia"},
	}
	experienceMin := map[string][]string{
		"en": {"at least", "minimum", "min", "more than", "over"},
		"fr": {"au moins", "minimum", "min", "plus de"},
		"es": {"al menos", "minimo", "minimum", "mas de"},
	}
	proficiency := map[string][]string{
		"en": {
			"fluent", "fluently", "fluency", "required", "requirements", "mandatory", "must", "native", "proficient",
			"proficiency", "bilingual", "multilingual", "spoken", "written", "conversational",
			"professional", "mother tongue", "command", "working knowledge", "qualifications", "a1", "a2", "b1", "b2", "c1", "c2",
		},
		"fr": {
			"courant", "courante", "couramment", "obligatoire", "requis", "requise", "exige", "exigences",
			"maternelle", "maternel", "bilingue", "maitrise", "maitriser", "niveau",
			"professionnel", "professionnelle", "a1", "a2", "b1", "b2", "c1", "c2",
		},
		"es": {
			"fluido", "fluida", "fluidez", "obligatorio", "obligatoria", "requerido", "requerida",
			"requisito", "requisitos", "nativo", "nativa", "bilingue", "dominio", "dominar", "nivel",
			"profesional", "imprescindible", "a1", "a2", "b1", "b2", "c1", "c2",
		},
	}
	required := map[string][]string{
		"en": {
			"requirements", "required", "must have", "must-have", "qualifications",
			"what you need", "what you'll need", "what you will need", "essential", "mandatory",
			"we expect", "you have", "you bring",
		},
		"fr": {
			"exigences", "exige", "requis", "requise", "obligatoire", "indispensable",
			"profil recherche", "competences requises", "vous avez",
		},
		"es": {
			"requisitos", "requerido", "requerida", "obligatorio", "imprescindible",
			"perfil requerido", "que necesitas", "experiencia requerida",
		},
	}
	preferred := map[string][]string{
		"en": {
			"nice to have", "nice-to-have", "preferred", "bonus", "a plus", "is a plus",
			"would be a plus", "good to have", "desirable", "optional", "plus", "advantageous",
		},
		"fr": {
			"atouts", "souhaite", "souhaitee", "un plus", "apprecie", "appreciee",
			"idealement", "bonus", "serait un plus", "en option",
		},
		"es": {
			"deseable", "se valora", "valoramos", "un plus", "bonus", "idealmente",
			"preferentemente", "se apreciara", "opcional", "seria un plus",
		},
	}
	langs := make(map[string]Language, 3)
	for _, code := range []string{"en", "fr", "es"} {
		skills := append([]Skill(nil), base...)
		for i := range skills {
			if extra, ok := localized[code][skills[i].Name]; ok {
				skills[i].Aliases = append(append([]string(nil), skills[i].Aliases...), extra...)
			}
		}
		langs[code] = Language{
			Seniority:      seniority[code],
			SeniorityRoles: seniorityRoles[code],
			Employment:     employment[code],
			Remote:         remote[code],
			Relocation:     relocation[code],
			Experience:     experience[code],
			ExperienceMin:  experienceMin[code],
			Proficiency:    proficiency[code],
			Languages:      spoken,
			Skills:         skills,
			Required:       required[code],
			Preferred:      preferred[code],
		}
	}
	return Lexicon{Languages: langs, Regions: defaultRegions()}
}
